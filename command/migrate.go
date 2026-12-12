package command

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wisp/config"
	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-agent/harness/claude"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// migrateStep is one task wisp migrate moves: a lone worktree or a task
// from the old layout, or a task whose move a run cut short.
type migrateStep struct {
	Task      string           // the task's name after the move
	Worktrees []*task.Worktree // its records, as they are now
	From, To  string           // the old folder (lone worktree or task folder) and the new task folder or worktree
	Skip      string           // why it's skipped, "" to move
	Live      bool             // its session is running, or ran until a run cut short stopped it
	// Folder is the task's folder after the move: To, or for a lone
	// worktree the task folder To is in.
	Folder string
	// Finish: a run cut short moved the records already; the task's
	// settings and session are left to do.
	Finish bool
	// Clients are terminals to switch to the task once its session is
	// running again.
	Clients []string
}

// name is how the step names what it moves: the old session's name
// (backend/feat for a lone worktree).
func (s migrateStep) name() string {
	if s.Finish || len(s.Worktrees) == 0 {
		return s.Task
	}
	return s.Worktrees[0].SessionName()
}

// newPath is where a worktree's folder goes.
func (s migrateStep) newPath(w *task.Worktree) string { return task.MovePath(w.Path, s.From, s.To) }

const migrateUsage = "usage: wisp migrate [--yes] [--name <old>=<new>]…"

// RunMigrate is `wisp migrate [--yes]`: it moves every lone worktree and
// task from the old layout into tasks_dir. Without --yes it prints the
// plan and changes nothing. Each step can be cut short anywhere and the
// next run finishes it; see migrateOne.
func RunMigrate(args []string) error {
	args, yes := takeFlag(args, "--yes")
	args, names, ok := takeValues(args, "--name")
	if !ok || len(args) != 0 {
		return errs.UsageText(migrateUsage)
	}
	if err := refuseAgent(caller(), "task", "migrate", policycheck.Facts{}); err != nil {
		return err
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if yes {
		// Held until this returns; the detached move of your own task
		// waits for it.
		lock, err := migrateLock(false)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	steps, err := migratePlanNamed(st, cfg, liveAgentStatuses(st), names)
	if err != nil {
		return err
	}
	trash := oldTrashEntries(cfg)
	if len(steps) == 0 && len(trash) == 0 {
		fmt.Println("wisp: nothing to migrate")
		all, _ := task.List(st)
		printUnmanaged(cfg, unmanagedOld(cfg, all))
		if cfg.OldRoot != "" {
			fmt.Printf("wisp: delete worktree_dir from %s\n", configPath())
		}
		return nil
	}
	own := ownTaskID(st)
	printPlan(cfg, steps, own, trash)
	if !yes {
		all, _ := task.List(st)
		printUnmanaged(cfg, unmanagedOld(cfg, all))
		fmt.Println("wisp: wisp migrate --yes moves them")
		return nil
	}

	cwd, _ := os.Getwd()
	var ownStep *migrateStep
	failed, skipped, moved := 0, 0, 0
	for i := range steps {
		s := steps[i]
		switch {
		case s.Skip != "":
			skipped++
			continue
		case isOwn(s, own):
			ownStep = &steps[i] // last: this runs in its session
			continue
		}
		if err := migrateOne(st, cfg, s); err != nil {
			failed++
			fmt.Fprintf(os.Stderr, "wisp: %s: %v\n", s.name(), err)
			continue
		}
		if s.Finish {
			fmt.Printf("wisp: finished moving %s\n", s.Task)
		} else {
			moved++
			fmt.Printf("wisp: moved %s to %s\n", s.name(), s.To)
		}
		if cwd == s.From || paths.Inside(cwd, s.From) {
			fmt.Printf("wisp: your shell's folder moved: cd %s\n", s.newPathOf(cwd))
		}
	}
	if n, err := moveOldTrash(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: moving the old trash: %v\n", err)
	} else if n > 0 {
		fmt.Printf("wisp: moved %d %s from the old trash into %s\n", n, plural(n, "entry", "entries"), trashDir(cfg))
	}
	all, _ := task.List(st)
	printUnmanaged(cfg, unmanagedOld(cfg, all))
	if moved > 0 || ownStep != nil {
		fmt.Println("wisp: if a repo uses mise, its moved worktrees may need mise trust again: mise trusts a folder by its path")
	}

	switch {
	case failed > 0:
		fmt.Fprintln(os.Stderr, "wisp: run wisp migrate again to finish what failed")
	case skipped > 0:
		fmt.Println("wisp: run wisp migrate again once the skipped ones can move")
	case cfg.OldRoot != "" && ownStep != nil:
		fmt.Printf("wisp: once %s has moved, everything is in %s: delete worktree_dir from %s\n", ownStep.name(), cfg.TasksDir, configPath())
	case cfg.OldRoot != "":
		fmt.Printf("wisp: everything is in %s: delete worktree_dir from %s\n", cfg.TasksDir, configPath())
	}
	// Last: it stops the session this runs in.
	if ownStep != nil {
		first := ownStep.Worktrees[0]
		for _, pid := range handStartedClaudes(ownStep.From, runningSession(first)) {
			fmt.Printf("wisp: a Claude Code you started yourself runs in %s (pid %d); it isn't wisp's to resume: restart it in %s\n", ownStep.From, pid, ownStep.Folder)
		}
		// The detached move plans again: the name it moves under is kept.
		if err := task.SetMigrateName(st, first.TaskID, ownStep.Task); err != nil {
			return err
		}
		if err := spawnMigrate(*ownStep); err != nil {
			return err
		}
	}
	if failed > 0 {
		return errs.Quiet(errs.Internal) // each failure is said above
	}
	return nil
}

// isOwn reports whether a step stops the session this runs in (own is
// that task's id).
func isOwn(s migrateStep, own task.ID) bool {
	return own != "" && !s.Finish && s.Worktrees[0].TaskID == own
}

// newPathOf is where a path inside the step's folder goes.
func (s migrateStep) newPathOf(p string) string { return task.MovePath(p, s.From, s.To) }

// printPlan says what migrate moves, and what it skips and why.
func printPlan(cfg *config.Config, steps []migrateStep, own task.ID, trash []string) {
	var moves, skips []string
	for _, s := range steps {
		if s.Skip != "" {
			skips = append(skips, fmt.Sprintf("  %s: %s", s.name(), s.Skip))
			continue
		}
		line := fmt.Sprintf("  %s → %s", s.name(), s.To)
		if s.Finish {
			line = fmt.Sprintf("  %s: finishing a move a run cut short", s.Task)
		}
		var notes []string
		switch {
		case s.Live && s.Finish:
			notes = append(notes, "its session starts again")
		case s.Live:
			notes = append(notes, "its session stops, and starts again once moved")
		}
		if !s.Finish && s.Task != oldName(s.Worktrees[0]) {
			notes = append(notes, "as the task "+s.Task)
		}
		if isOwn(s, own) {
			notes = append(notes, "you're in it: it moves last, in the background")
		}
		if len(notes) > 0 {
			line += " (" + strings.Join(notes, "; ") + ")"
		}
		moves = append(moves, line)
	}
	if len(moves) > 0 {
		fmt.Printf("wisp: moving into %s:\n%s\n", cfg.TasksDir, strings.Join(moves, "\n"))
	}
	if len(skips) > 0 {
		fmt.Printf("wisp: skipping:\n%s\n", strings.Join(skips, "\n"))
	}
	if len(trash) > 0 {
		fmt.Printf("wisp: %d %s in the old trash %s into %s\n", len(trash), plural(len(trash), "entry", "entries"), plural(len(trash), "moves", "move"), trashDir(cfg))
	}
}

func printUnmanaged(cfg *config.Config, paths []string) {
	if len(paths) == 0 {
		return
	}
	fmt.Printf("wisp: wisp doesn't manage these in %s, so they stay where they are:\n  %s\n", cfg.OldRoot, strings.Join(paths, "\n  "))
}

// takeValues removes each `flag value` (or flag=value) from args and
// returns the values; ok is false for a flag with no value.
func takeValues(args []string, flag string) (rest, values []string, ok bool) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == flag:
			if i+1 >= len(args) {
				return nil, nil, false
			}
			values = append(values, args[i+1])
			i++
		case strings.HasPrefix(a, flag+"="):
			values = append(values, strings.TrimPrefix(a, flag+"="))
		default:
			rest = append(rest, a)
		}
	}
	return rest, values, true
}

// migrateLock takes the lock that keeps two migrates from moving at once,
// waiting for it when wait is set. Closing it lets it go, and so does the
// process ending; callers close it when they return.
func migrateLock(wait bool) (*os.File, error) {
	path := filepath.Join(filepath.Dir(sqlite.DefaultPath()), "migrate.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errs.New(errs.Conflict, "a wisp migrate is already running (it may be moving the task you ran it from); run it again once it's done")
		}
		return nil, err
	}
	return f, nil
}

func configPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "wisp", "config.toml")
}

// migratePlan lists what migrate moves: each lone worktree and task from
// the old layout, and each task whose move a run cut short, with why any
// is skipped. statusOf gives the statuses of a task's live agents.
func migratePlan(st *sqlite.Store, cfg *config.Config, statusOf func(*task.Worktree) []string) ([]migrateStep, error) {
	return migratePlanNamed(st, cfg, statusOf, nil)
}

// migratePlanNamed is migratePlan with --name's renames, each
// <old>=<new>: <old> is a lone worktree (<repo>/<name>, or a name only one
// has) or an old task, which moves as the task <new>.
func migratePlanNamed(st *sqlite.Store, cfg *config.Config, statusOf func(*task.Worktree) []string, names []string) ([]migrateStep, error) {
	all, err := task.List(st)
	if err != nil {
		return nil, err
	}
	byTask := map[task.ID][]*task.Worktree{}
	var ids []task.ID
	for _, w := range all {
		if _, ok := byTask[w.TaskID]; !ok {
			ids = append(ids, w.TaskID)
		}
		byTask[w.TaskID] = append(byTask[w.TaskID], w)
	}
	var steps []migrateStep
	recorded := map[int]string{} // the name a move cut short began under, by step
	for _, id := range ids {
		members := byTask[id]
		ms, err := task.GetMigrateState(st, id)
		if err != nil {
			return nil, err
		}
		if ms.Finish {
			f := members[0].Folder
			steps = append(steps, migrateStep{Task: members[0].TaskName, Worktrees: members, From: f, To: f, Folder: f, Finish: true, Live: ms.Rebuild})
			continue
		}
		old := false
		for _, m := range members {
			old = old || isOldLayout(cfg, m)
		}
		if !old {
			continue
		}
		s := migrateStep{Worktrees: members, Task: oldName(members[0])}
		if ms.Name != "" {
			s.Task = ms.Name
			recorded[len(steps)] = ms.Name
		}
		s.Live = ms.Rebuild || runningSession(members[0]) != ""
		steps = append(steps, s)
	}
	if err := applyNames(st, steps, names); err != nil {
		return nil, err
	}
	for i := range steps {
		s := &steps[i]
		if s.Finish {
			continue
		}
		s.place(cfg)
		if r, ok := recorded[i]; ok && r != s.Task && !lexists(s.From) {
			s.Skip = fmt.Sprintf("a run cut short moved it as %s; run wisp migrate again without --name for it", r)
			continue
		}
		skip, err := migrateSkip(st, cfg, *s, statusOf)
		if err != nil {
			return nil, err
		}
		s.Skip = skip
	}

	// Two that would become one task: migrate asks rather than merging.
	byName := map[string][]int{}
	for i, s := range steps {
		if !s.Finish {
			byName[s.Task] = append(byName[s.Task], i)
		}
	}
	for name, idx := range byName {
		if len(idx) < 2 {
			continue
		}
		sort.Slice(idx, func(a, b int) bool { return steps[idx[a]].name() < steps[idx[b]].name() })
		var repos, olds []string
		lone := true
		for _, i := range idx {
			w := steps[i].Worktrees[0]
			lone = lone && !w.InTask
			repos = append(repos, w.RepoName)
			olds = append(olds, steps[i].name())
		}
		sort.Strings(repos)
		msg := fmt.Sprintf("%s would become one task called %s: rename one first", strings.Join(olds, " and "), name)
		if lone {
			msg = fmt.Sprintf("%s worktrees called %s (in %s) would become one task: rename one first", count(len(idx)), name, strings.Join(repos, ", "))
		}
		msg += "; " + rerunWith(steps[idx[0]])
		for _, i := range idx {
			steps[i].Skip = msg
		}
	}
	sort.SliceStable(steps, func(i, j int) bool {
		if steps[i].Task != steps[j].Task {
			return steps[i].Task < steps[j].Task
		}
		return steps[i].From < steps[j].From
	})
	return steps, nil
}

// oldName is the task name a lone worktree or old task moves as, unless
// --name gives another: its own name.
func oldName(w *task.Worktree) string {
	if w.InTask {
		return w.TaskName
	}
	return w.Name
}

// place sets where the step moves to, from its task's name.
func (s *migrateStep) place(cfg *config.Config) {
	first := s.Worktrees[0]
	s.Folder = filepath.Join(cfg.TasksDir, s.Task)
	if first.InTask {
		s.From, s.To = first.Folder, s.Folder
	} else {
		s.From, s.To = first.Path, filepath.Join(s.Folder, first.RepoName)
	}
}

// nameKey is how --name names what a step moves: <repo>/<name> for a lone
// worktree, the task's name for a task.
func nameKey(w *task.Worktree) string {
	if w.InTask {
		return w.TaskName
	}
	return w.Qualified()
}

// rerunWith is the flag that would move a step under another name.
func rerunWith(s migrateStep) string {
	w := s.Worktrees[0]
	suggested := oldName(w) + "-task"
	if !w.InTask {
		suggested = w.Name + "-" + w.RepoName
	}
	return fmt.Sprintf("rerun with --name %s=%s", nameKey(w), suggested)
}

// applyNames gives the steps --name names their new task names. A --name
// that names nothing to migrate is ignored with a warning: a rerun with
// the same flags must go on once an earlier run moved what it names.
func applyNames(st *sqlite.Store, steps []migrateStep, names []string) error {
	for _, n := range names {
		key, to, ok := strings.Cut(n, "=")
		if !ok || key == "" || to == "" {
			return fmt.Errorf("--name %s: give it as <old>=<new>", n)
		}
		var found []int
		for i, s := range steps {
			if s.Finish {
				continue
			}
			w := s.Worktrees[0]
			if nameKey(w) == key || (!strings.Contains(key, "/") && !w.InTask && w.Name == key) {
				found = append(found, i)
			}
		}
		switch len(found) {
		case 0:
			if m := movedAs(st, key, to); m != "" {
				fmt.Fprintf(os.Stderr, "wisp: warning: %s was already moved as %s; ignoring --name %s\n", key, m, n)
			} else {
				fmt.Fprintf(os.Stderr, "wisp: warning: nothing to migrate is called %s; ignoring --name %s\n", key, n)
			}
		case 1:
			steps[found[0]].Task = to
		default:
			var keys []string
			for _, i := range found {
				keys = append(keys, nameKey(steps[i].Worktrees[0])+"="+to)
			}
			return fmt.Errorf("--name %s: more than one is called %s; use one of --name %s", n, key, strings.Join(keys, ", --name "))
		}
	}
	return nil
}

// movedAs is the task an earlier run moved what --name's key names into:
// the newest migrated event from it, or else the task named to, when
// there is one. "" when neither says it moved.
func movedAs(st *sqlite.Store, key, to string) string {
	if evs, err := eventlog.Find(st.DB, eventlog.Migrated, "", "", ""); err == nil {
		for _, e := range evs {
			from, _ := e.Detail["from"].(string)
			if from == key || (!strings.Contains(key, "/") && strings.HasSuffix(from, "/"+key)) {
				return e.Task
			}
		}
	}
	if t, err := task.FindTask(st, to); err == nil && t != nil {
		return to
	}
	return ""
}

func count(n int) string {
	if n == 2 {
		return "two"
	}
	return strconv.Itoa(n)
}

// agentSkip is why a task whose agents have these statuses can't stop
// now, or "".
func agentSkip(statuses []string) string {
	for _, want := range []status.Status{status.Working, status.NeedsYou} {
		for _, got := range statuses {
			if status.Status(got) != want {
				continue
			}
			if want == status.Working {
				return "an agent in it is working, and stopping it would lose its turn; run wisp migrate again once it's done"
			}
			return "an agent in it is waiting on you, and stopping it would lose the question; answer it, then run wisp migrate again"
		}
	}
	return ""
}

// migrateSkip says why a step can't move now, or "" when it can. Its error
// is a failed lookup.
func migrateSkip(st *sqlite.Store, cfg *config.Config, s migrateStep, statusOf func(*task.Worktree) []string) (string, error) {
	first := s.Worktrees[0]
	if reason := agentSkip(statusOf(first)); reason != "" {
		return reason, nil
	}
	for _, m := range s.Worktrees {
		if !isOldLayout(cfg, m) {
			return fmt.Sprintf("%s is in %s already, and the rest of its task isn't; move it by hand", m.Path, cfg.TasksDir), nil
		}
		if worktree.IsMainCheckout(m.Path) {
			return fmt.Sprintf("%s is a repository's main checkout, not a worktree, and wisp doesn't move repositories: move it somewhere else yourself, and wisp migrate then moves only its record (wisp remove forgets it)", m.Path), nil
		}
		if first.InTask && !paths.Inside(m.Path, s.From) {
			return fmt.Sprintf("its %s worktree, %s, is outside its folder %s", m.RepoName, m.Path, s.From), nil
		}
	}
	if task.ValidateName(s.Task) != nil {
		return fmt.Sprintf("%s can't be a task's name (letters, digits, - and _ only); %s", s.Task, rerunWith(s)), nil
	}
	if t, _ := findTask(st, s.Task); t != nil && t.ID != first.TaskID {
		return fmt.Sprintf("a task called %s already exists: rename one first; %s", s.Task, rerunWith(s)), nil
	}
	if isRepo, err := isRepoName(st, s.Task); err != nil {
		return "", err
	} else if isRepo {
		return fmt.Sprintf("%s is a repo's name, which a task can't have: rename it first; %s", s.Task, rerunWith(s)), nil
	}
	if reason := destinationTaken(s); reason != "" {
		return reason, nil
	}
	if s.Task != first.SessionName() && tmux.SessionExists(s.Task) && !tagNames(sessionTagOf(s.Task), first.TaskID) {
		return fmt.Sprintf("a tmux session called %s is running", s.Task), nil
	}
	return "", nil
}

// destinationTaken says what's in the way at the step's destination: a
// folder that isn't this step's own, half-moved by a run cut short.
// Nothing there is overwritten or merged into.
func destinationTaken(s migrateStep) string {
	if lexists(s.To) && (lexists(s.From) || !movedHere(s)) {
		return fmt.Sprintf("%s already exists; wisp won't move %s over it", s.To, s.From)
	}
	// A lone worktree's new task folder holds only what its move put there.
	if s.Folder != s.To {
		entries, _ := os.ReadDir(s.Folder)
		for _, e := range entries {
			if e.Name() != filepath.Base(s.To) && e.Name() != ".claude" {
				return fmt.Sprintf("%s already exists and holds %s; wisp won't make a task of it", s.Folder, e.Name())
			}
		}
	}
	return ""
}

func lexists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// movedHere reports whether the folder at the step's destination is its
// own, moved there by a run cut short before git or the records followed:
// each worktree there is the one git knows as the step's.
func movedHere(s migrateStep) bool {
	found := false
	for _, m := range s.Worktrees {
		to := s.newPath(m)
		if !lexists(to) {
			continue
		}
		if !sameWorktree(m.Path, to) {
			return false
		}
		found = true
	}
	return found
}

// sameWorktree reports whether the checkout at to is the worktree git
// registered at from: its .git file names git's folder for it, and that
// points back at from (git not told yet) or to (repaired).
func sameWorktree(from, to string) bool {
	b, err := os.ReadFile(filepath.Join(to, ".git"))
	if err != nil {
		return false
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if !ok {
		return false
	}
	admins := []string{gitdir}
	if !filepath.IsAbs(gitdir) {
		// worktree.useRelativePaths: relative to where it was, or is.
		admins = []string{filepath.Join(to, gitdir), filepath.Join(from, gitdir)}
	}
	for _, admin := range admins {
		back, err := os.ReadFile(filepath.Join(admin, "gitdir"))
		if err != nil {
			continue
		}
		p := strings.TrimSpace(string(back))
		if !filepath.IsAbs(p) {
			p = filepath.Join(admin, p)
		}
		p = paths.Real(p)
		if p == paths.Real(filepath.Join(from, ".git")) || p == paths.Real(filepath.Join(to, ".git")) {
			return true
		}
	}
	return false
}

// runningSession is the name of a task's running session, "" when it
// isn't running: the one tagged with its id, or one of its name that
// isn't another's.
func runningSession(w *task.Worktree) string {
	if s := tmux.SessionWithID(string(w.TaskID)); s != "" {
		return s
	}
	if name := w.SessionName(); tmux.SessionExists(name) {
		if tag := sessionTagOf(name); tag == "" || tagNames(tag, w.TaskID) {
			return name
		}
	}
	return ""
}

// liveAgentStatuses gives the statuses of a task's agents in panes tmux
// has now: a status left on a pane that's gone means nothing.
func liveAgentStatuses(st *sqlite.Store) func(*task.Worktree) []string {
	isLive := liveTest(st)
	return func(w *task.Worktree) []string {
		panes, _ := status.SessionPanes(st, w.TaskID.Qid())
		var out []string
		for _, p := range panes {
			if p.Status != status.None && isLive(agent.Resume{PaneID: p.ID, TmuxPane: p.TmuxPane}) {
				out = append(out, string(p.Status))
			}
		}
		return out
	}
}

// migrateOne moves one task into the new layout, in an order that a run
// cut short between any two steps leaves for the next run to finish,
// never to do twice or lose:
//
//  0. Check what can be checked before anything changes: each worktree's
//     repo can be found (or git couldn't follow the move), the move is a
//     rename on one disk, and, again now, no agent is mid-turn or waiting.
//  1. Record the name it moves under (so a run cut short finishes under
//     it, with --name or without). If its session runs, mark the task to
//     be rebuilt, save its snapshot and stop it. Cut short here, the next
//     run sees the mark and rebuilds it once moved.
//  2. Move the folder, then git worktree repair. Cut short between them,
//     the next run finds the folder at the new place and git's record of
//     it at the old (movedHere), and repairs again.
//  3. Link Claude's conversation folders, before the records: once the
//     records move, the old folder is forgotten. Links already there stay.
//  4. Move the records and record the migrated event, in one transaction,
//     which leaves the task marked unfinished.
//  5. Write the task's settings, rebuild its session if it was running,
//     and clear the marks. Cut short in here, the next run finds the task
//     unfinished and does them again; a session already running isn't
//     rebuilt.
//
// A step that fails after stopping the session, before the records move,
// puts the folder back and starts the session again where it was.
func migrateOne(st *sqlite.Store, cfg *config.Config, s migrateStep) error {
	if s.Skip != "" {
		return errors.New(s.Skip)
	}
	clients := s.Clients
	if !s.Finish {
		if err := migrateMove(st, cfg, s, &clients); err != nil {
			return err
		}
	}
	return migrateFinish(st, cfg, s.Worktrees[0].TaskID, clients)
}

// migrateMove is migrateOne's steps 0 to 4.
func migrateMove(st *sqlite.Store, cfg *config.Config, s migrateStep, clients *[]string) error {
	first := s.Worktrees[0]
	oldSession := first.SessionName()
	ms, err := task.GetMigrateState(st, first.TaskID)
	if err != nil {
		return err
	}
	// fail reports a failure before the records moved. A session migrate
	// stopped, in this run or one cut short, starts again where it was,
	// when the folder is there.
	stopped := ms.Rebuild
	fail := func(err error) error {
		if !stopped {
			return err
		}
		if !lexists(s.From) {
			return fmt.Errorf("%w; its session starts again once wisp migrate moves it", err)
		}
		if rerr := restartSession(st, cfg, first.TaskID, *clients); rerr != nil {
			return fmt.Errorf("%w; and starting its session again where it was: %v", err, rerr)
		}
		*clients = nil
		return fmt.Errorf("%w; its session is running again where it was", err)
	}

	// The repos, found before the move while git still knows the old place.
	repoDirs := map[worktree.ID]string{}
	for _, m := range s.Worktrees {
		repoDirs[m.ID] = migrateRepoDir(st, m, s)
		if repoDirs[m.ID] == "" && (worktree.IsLinked(m.Path) || worktree.IsLinked(s.newPath(m))) {
			return fail(fmt.Errorf("can't find the %s repo of %s, so git couldn't follow its move; run wisp migrate from inside that repo", m.RepoName, m.Path))
		}
	}
	if err := sameDisk(s.From, s.To); err != nil {
		return fail(err)
	}
	session := runningSession(first)
	if session != "" {
		if reason := agentSkip(liveAgentStatuses(st)(first)); reason != "" {
			return errors.New(reason)
		}
	}
	actor := currentActor(st) // before its session, and the pane this may run in, goes

	if err := task.SetMigrateName(st, first.TaskID, s.Task); err != nil {
		return err
	}
	var byHand []int
	if session != "" {
		if err := task.SetMigrateRebuild(st, first.TaskID); err != nil {
			return err
		}
		captureSnapshots(st, processes())
		byHand = handStartedClaudes(s.From, session)
		for _, c := range clientsOn(session) {
			switchAway(c)
			*clients = append(*clients, c)
		}
		if err := tmux.KillSession(session); err != nil {
			return fmt.Errorf("stopping its session: %w", err)
		}
		stopped = true
	} else {
		byHand = handStartedClaudes(s.From, "")
	}

	moved, err := moveFolder(s.From, s.To)
	if err != nil {
		return fail(err)
	}
	for _, m := range s.Worktrees {
		to := s.newPath(m)
		if !worktree.IsLinked(to) {
			continue // gone, or a folder git doesn't know
		}
		out, err := git.WorktreeRepair(repoDirs[m.ID], to)
		if err == nil {
			continue
		}
		msg := strings.TrimSpace(string(out))
		if !moved {
			return fail(fmt.Errorf("git couldn't follow the move of %s to %s: %s", m.Path, to, msg))
		}
		if !moveBack(s, repoDirs) {
			return fail(fmt.Errorf("git couldn't follow the move of %s to %s, and it couldn't be moved back: %s; run wisp migrate again", m.Path, to, msg))
		}
		return fail(fmt.Errorf("git couldn't follow the move of %s, so it's back where it was: %s", m.Path, msg))
	}

	transcripts, _ := conversation.TranscriptsOf(st.DB, first.TaskID.Qid()) // best effort: with none read, no folder is linked
	linkClaudeProjects(transcripts, s.From, s.Folder)
	if s.To != s.Folder {
		linkClaudeProjects(transcripts, s.From, s.To) // agents that ran in a repo's window
	}

	m := task.Move{Name: s.Task, From: s.From, To: s.To, Folder: s.Folder, AgentWindow: agentWindow(cfg)}
	if !first.InTask {
		m.Repo = first.RepoName
	}
	e := eventlog.Event{Kind: eventlog.Migrated, Task: s.Task, TaskID: first.TaskID.Qid(), Actor: actor,
		Detail: map[string]any{"from": oldSession, "from_folder": s.From, "to_folder": s.To}}
	if err := migrateRecords(st, first.TaskID, m, e); err != nil {
		if moved && moveBack(s, repoDirs) {
			return fail(fmt.Errorf("moving its records: %v; its folder is back where it was", err))
		}
		return fail(fmt.Errorf("moved %s to %s, but not its records: %v; run wisp migrate again", s.From, s.To, err))
	}
	// A lone worktree's repo folder in the old root, once empty.
	if !first.InTask && paths.Inside(filepath.Dir(s.From), cfg.OldRoot) {
		os.Remove(filepath.Dir(s.From))
	}
	for _, pid := range byHand {
		fmt.Printf("wisp: a Claude Code you started yourself runs in %s (pid %d); it isn't wisp's to resume: restart it in %s\n", s.From, pid, s.Folder)
	}
	return nil
}

// migrateRecords moves a task's records into the new layout in one
// transaction: its worktrees' paths (worktree), its name and folder and
// the migrated event (task), its session's tmux name (session), its
// snapshot's windows and pane folders (snapshot) and its agents' resume
// folders (agent). An agent's folder moves as its pane's window says: the
// snapshot tells which panes are in agent windows. A failure in any part
// leaves them all as they were.
func migrateRecords(st *sqlite.Store, taskID task.ID, m task.Move, e eventlog.Event) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed

	if err := moveMembers(tx, taskID, func(w worktree.Worktree) (string, string) {
		return w.Name, m.Path(w.Path, false)
	}); err != nil {
		return err
	}
	if err := task.Migrate(tx, taskID, m, e); err != nil {
		return err
	}
	if err := session.Rename(tx, taskID.Qid(), m.Name); err != nil {
		return err
	}
	agentPane, err := snapshot.MoveDirs(tx, taskID.Qid(), m.Path, m.AgentWindow, m.Window)
	if err != nil {
		return err
	}
	if err := agent.MoveResumeDirs(tx, taskID.Qid(), func(cwd string, paneID pane.ID) string { return m.Path(cwd, agentPane[paneID]) }); err != nil {
		return err
	}
	return tx.Commit()
}

// moveBack puts a step's folder back where it was and tells git; false
// when it couldn't be moved.
func moveBack(s migrateStep, repoDirs map[worktree.ID]string) bool {
	if os.MkdirAll(filepath.Dir(s.From), 0o755) != nil || os.Rename(s.To, s.From) != nil {
		return false
	}
	for _, w := range s.Worktrees {
		if repoDirs[w.ID] != "" && worktree.IsLinked(w.Path) {
			// Best-effort: the folder is back either way; a stale git link
			// is what `git worktree repair` fixes later.
			_, _ = git.WorktreeRepair(repoDirs[w.ID], w.Path)
		}
	}
	if s.Folder != s.To {
		os.Remove(s.Folder) // made for the move; only when empty
	}
	return true
}

// sameDisk refuses a move that isn't a rename on one disk: wisp never
// copies a worktree.
func sameDisk(from, to string) error {
	var a, b syscall.Stat_t
	if syscall.Lstat(from, &a) != nil {
		return nil // nothing to move
	}
	dir := filepath.Dir(to)
	for !lexists(dir) && filepath.Dir(dir) != dir {
		dir = filepath.Dir(dir)
	}
	if syscall.Stat(dir, &b) != nil || a.Dev == b.Dev {
		return nil
	}
	return fmt.Errorf("%s and %s are on different disks, and wisp moves a folder only by renaming it: put tasks_dir on the old one's disk", from, dir)
}

// migrateFinish is migrateOne's step 5: the task's settings, its session
// if migrate stopped it, and the terminals that were on it.
func migrateFinish(st *sqlite.Store, cfg *config.Config, taskID task.ID, clients []string) error {
	t, err := task.GetTask(st, taskID)
	if err != nil {
		return err
	}
	writeTaskSettings(cfg, t.Folder)
	if members, err := task.Members(st, taskID); err == nil {
		linkTaskSkills(t.Folder, members, true)
	} else {
		fmt.Fprintf(os.Stderr, "wisp: warning: not linking the task's skills: %v\n", err)
	}
	if err := restartSession(st, cfg, taskID, clients); err != nil {
		return fmt.Errorf("moved, but starting its session again: %w; run wisp migrate again", err)
	}
	return nil
}

// restartSession builds again the session migrate stopped, if it isn't
// running, switches the terminals that were on it back, and clears the
// task's migrate marks.
func restartSession(st *sqlite.Store, cfg *config.Config, taskID task.ID, clients []string) error {
	members, err := task.Members(st, taskID)
	if err != nil || len(members) == 0 {
		return err
	}
	ms, err := task.GetMigrateState(st, taskID)
	if err != nil {
		return err
	}
	name := members[0].SessionName()
	if ms.Rebuild && runningSession(members[0]) == "" {
		if gone := goneWorktrees(members); gone != "" {
			fmt.Printf("wisp: %s's session isn't started again: the worktree of %s is gone\n", name, gone)
		} else {
			snap, _ := snapshot.Get(st, taskID.Qid())
			recs := loadRecords(st, []string{string(taskID)})
			starts, err := buildSession(st, cfg, members, snap, recs)
			startAgents(st, starts, &summary{})
			if err != nil {
				return err
			}
			tagPanes(st, name)
		}
	}
	if tmux.SessionExists(name) {
		for _, c := range clients {
			if err := tmux.SwitchClient(c, tmux.SessionTarget(name)); err != nil {
				fmt.Printf("wisp: couldn't switch %s to %s: %v\n", c, name, err)
			}
		}
	}
	return task.FinishMigrate(st, taskID)
}

// moveFolder renames from to to, making to's folder. moved is false when
// from isn't there: a run cut short moved it already, or it's gone.
// Nothing is ever moved over what's at to.
func moveFolder(from, to string) (moved bool, err error) {
	if !lexists(from) {
		return false, nil
	}
	if lexists(to) {
		return false, fmt.Errorf("%s already exists; wisp won't move %s over it", to, from)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return false, err
	}
	if err := os.Rename(from, to); err != nil {
		if errors.Is(err, syscall.EXDEV) {
			return false, fmt.Errorf("%s and %s are on different disks, and wisp moves a folder only by renaming it: put tasks_dir on the old one's disk", from, filepath.Dir(to))
		}
		return false, err
	}
	return true, nil
}

// migrateRepoDir is a worktree's main checkout, from where it is or where
// a run cut short moved it, or from the records.
func migrateRepoDir(st *sqlite.Store, w *task.Worktree, s migrateStep) string {
	for _, p := range []string{w.Path, s.newPath(w)} {
		if worktree.IsLinked(p) {
			if dir := repo.MainCheckout(p); dir != "" {
				return dir
			}
		}
	}
	return findRepoOf(st, w)
}

// agentWindow reports whether a [[windows]] window of this name starts an
// agent.
func agentWindow(cfg *config.Config) func(string) bool {
	return func(name string) bool {
		for _, w := range cfg.Windows {
			if w.Name == name && isAgentCommand(w.Command, cfg.Restore.Allow) {
				return true
			}
		}
		return false
	}
}

// clientsOn lists the terminals showing a session.
func clientsOn(session string) []string {
	out, err := tmux.ListClients(session, "#{client_name}")
	if err != nil {
		return nil
	}
	var cs []string
	for _, c := range strings.Split(out, "\n") {
		if c = strings.TrimSpace(c); c != "" {
			cs = append(cs, c)
		}
	}
	return cs
}

// switchAway moves a terminal off its session, to its last session or the
// next, so stopping the session doesn't detach it.
func switchAway(client string) {
	_ = tmux.SwitchToLast(client) // no other session means nowhere to go
}

// handStartedClaudes lists the Claude Codes running in dir or below that
// aren't under the panes of session (whose agents migrate resumes): a
// Claude you started yourself isn't wisp's to resume.
var handStartedClaudes = func(dir, session string) []int {
	procs := processes()
	panes := map[int]bool{}
	if session != "" {
		out, _ := tmux.ListSessionPanes(session, "#{pane_pid}")
		for _, f := range strings.Fields(out) {
			if pid, err := strconv.Atoi(f); err == nil {
				panes[pid] = true
			}
		}
	}
	parent := map[int]int{}
	for _, p := range procs {
		parent[p.PID] = p.PPID
	}
	underPane := func(pid int) bool {
		for i := 0; pid > 1 && i < 64; i++ {
			if panes[pid] {
				return true
			}
			pid = parent[pid]
		}
		return false
	}
	var pids []string
	for _, p := range procs {
		if claude.IsClaude(strings.Fields(p.Args)) && !underPane(p.PID) {
			pids = append(pids, strconv.Itoa(p.PID))
		}
	}
	if len(pids) == 0 {
		return nil
	}
	// lsof fails for any pid that has exited meanwhile, and still lists
	// the rest.
	out, _ := process.Cwds(pids)
	cwds := process.ParseCwds(out)
	var found []int
	for _, pid := range slices.Sorted(maps.Keys(cwds)) {
		if cwd := cwds[pid]; paths.Real(cwd) == paths.Real(dir) || paths.Inside(paths.Real(cwd), paths.Real(dir)) {
			found = append(found, pid)
		}
	}
	return found
}

// ownTaskID is the id of the task whose session this runs in, "" outside
// one.
func ownTaskID(st *sqlite.Store) task.ID {
	name := tmux.CurrentSession()
	if name == "" {
		return ""
	}
	if id, _ := resolveSessionTag(st, sessionTagOf(name)); id != "" {
		return id
	}
	if t, _ := findTask(st, name); t != nil {
		return t.ID
	}
	return ""
}

func migrateLog() string { return stateLog("migrate.log") }

// spawnMigrate moves the task this runs in: stopping its session would
// stop this process, so a detached one does it, as remove's cleanup does,
// after this terminal switches away; it switches back once the task's
// session is running again.
func spawnMigrate(s migrateStep) error {
	session := runningSession(s.Worktrees[0])
	args := []string{"_migrate", string(s.Worktrees[0].TaskID)}
	client, err := tmux.DisplayMessage("", "#{client_name}")
	if err != nil {
		client = ""
	}
	if client != "" {
		if err := tmux.SwitchToLast(""); err != nil {
			return errs.New(errs.Internal, "couldn't switch away from %s to move it (%w); run wisp migrate from outside it", s.name(), err)
		}
		args = append(args, client)
	}
	if err := spawnDetached(args, nil, migrateLog()); err != nil {
		if client != "" && session != "" {
			_ = tmux.SwitchClient(client, tmux.SessionTarget(session)) // the error below is the one that matters
		}
		return errs.New(errs.Internal, "starting the move of %s: %w", s.name(), err)
	}
	fmt.Printf("wisp: moving %s in the background; your terminal comes back to it (log: %s)\n", s.name(), migrateLog())
	return nil
}

// spawnDetached starts this wisp with args in a session of its own, so it
// outlives the terminal and the tmux session it may stop, with env as its
// environment (nil: this process's), its output appended to logPath.
func spawnDetached(args, env []string, logPath string) error {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	return process.SpawnSelfDetached(args, env, logFile)
}

const migrateTaskUsage = "usage: wisp _migrate <task id> [client…]"

// RunMigrateTask is the internal `_migrate <task id> [client…]`: migrate's
// move of the task it ran in, detached, once that migrate has finished.
// Nobody watches its log, so a failure to plan or move also shows on the
// terminals, which go back to the task; a failure before then is only in
// the log. Only wisp migrate, which is the user's, starts it, so it
// refuses an agent too.
func RunMigrateTask(args []string) error {
	if len(args) < 1 {
		return errs.UsageText(migrateTaskUsage)
	}
	if err := refuseAgent(caller(), "task", "migrate-one", policycheck.Facts{}); err != nil {
		return err
	}
	// An argument that isn't a task's qid names no task: refuse it.
	id, err := task.ParseID(args[0])
	if err != nil {
		return errs.New(errs.Usage, "not a task id: %s", args[0])
	}
	clients := args[1:]
	fmt.Printf("%s migrating %s\n", time.Now().Format(time.RFC3339), args[0])
	lock, err := migrateLock(true)
	if err != nil {
		return err
	}
	defer lock.Close()
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	back := func() {
		w, err := task.Members(st, id)
		if err != nil || len(w) == 0 {
			return
		}
		if name := runningSession(w[0]); name != "" {
			for _, c := range clients {
				if err := tmux.SwitchClient(c, tmux.SessionTarget(name)); err != nil {
					fmt.Printf("wisp: couldn't switch %s to %s: %v\n", c, name, err)
				}
			}
		}
	}
	steps, err := migratePlan(st, cfg, liveAgentStatuses(st))
	if err != nil {
		tellMigrateFailed(err, clients, back, tmux.ShowMessageUntilKey)
		return err
	}
	for _, s := range steps {
		if s.Worktrees[0].TaskID != id {
			continue
		}
		s.Clients = clients
		if err := migrateOne(st, cfg, s); err != nil {
			err = fmt.Errorf("%s: %w", s.name(), err)
			tellMigrateFailed(err, clients, back, tmux.ShowMessageUntilKey)
			return err
		}
		fmt.Printf("wisp: moved %s to %s\n", s.name(), s.To)
		return nil
	}
	back()
	fmt.Println("wisp: nothing to move")
	return nil
}

// tellMigrateFailed sends the clients back to the task (back), then shows
// "wisp: couldn't migrate: <err> (log: <migrateLog>)" on each client, or
// on the current one when there are none. The failure is in the log too.
func tellMigrateFailed(err error, clients []string, back func(), show func(client, text string) error) {
	back()
	text := fmt.Sprintf("wisp: couldn't migrate: %s (log: %s)", err, migrateLog())
	if len(clients) == 0 {
		_ = show("", text)
	}
	for _, c := range clients {
		_ = show(c, text)
	}
}

// oldTrashEntries lists what's in the old root's trash.
func oldTrashEntries(cfg *config.Config) []string {
	if cfg.OldRoot == "" || filepath.Clean(cfg.OldRoot) == filepath.Clean(cfg.TasksDir) {
		return nil
	}
	dir := filepath.Join(cfg.OldRoot, ".trash")
	es, _ := os.ReadDir(dir)
	var out []string
	for _, e := range es {
		if e.Name() != ".lock" {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// moveOldTrash moves the old trash's entries into the new trash, for
// _purge to delete, under a new name when one is taken.
func moveOldTrash(cfg *config.Config) (int, error) {
	entries := oldTrashEntries(cfg)
	if len(entries) == 0 {
		return 0, nil
	}
	dir := trashDir(cfg)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	n := 0
	var first error
	for _, p := range entries {
		dest := filepath.Join(dir, filepath.Base(p))
		for i := 2; lexists(dest); i++ {
			dest = fmt.Sprintf("%s-%d", filepath.Join(dir, filepath.Base(p)), i)
		}
		if err := os.Rename(p, dest); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		n++
	}
	if n > 0 {
		startPurge(cfg)
	}
	return n, first
}

// unmanagedOld lists what's in the old root that wisp doesn't manage: no
// record's worktree or task folder, nor the trash. In a repo's folder
// (old/backend) it's the entries that aren't worktrees.
func unmanagedOld(cfg *config.Config, all []*task.Worktree) []string {
	if cfg.OldRoot == "" {
		return nil
	}
	known := map[string]bool{}
	repos := map[string]bool{}
	for _, w := range all {
		known[filepath.Clean(w.Path)] = true
		if w.Folder != "" {
			known[filepath.Clean(w.Folder)] = true
		}
		repos[w.RepoName] = true
	}
	entries, _ := os.ReadDir(cfg.OldRoot)
	var out []string
	for _, e := range entries {
		p := filepath.Join(cfg.OldRoot, e.Name())
		if e.Name() == ".trash" || known[p] {
			continue
		}
		if e.IsDir() && repos[e.Name()] {
			subs, _ := os.ReadDir(p)
			for _, sub := range subs {
				if sp := filepath.Join(p, sub.Name()); !known[sp] {
					out = append(out, sp)
				}
			}
			continue
		}
		out = append(out, p)
	}
	return out
}
