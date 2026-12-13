package command

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"wisp/config"
	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-orchestration/migrate"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-repo/repo"
	statusreport "wisp/lib/domain-status/report"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// migrateStep is one task wisp migrate moves: a lone worktree or a task
// from the old layout, or a task whose migrate was cut short.
type migrateStep struct {
	Task      string           // the task's name after the move
	Worktrees []*task.Worktree // its records, as they are now
	From, To  string           // the old folder (lone worktree or task folder) and the new task folder or worktree
	Skip      string           // why it's skipped, "" to move
	Live      bool             // its session is running, or ran until a migrate cut short stopped it
	// Folder is the task's folder after the move: To, or for a lone
	// worktree the task folder To is in.
	Folder string
	// Finish: a migrate cut short moved the records already; the task's
	// settings and session are left to do.
	Finish bool
	// Run is the task's migrate run that was cut short going forward
	// (parked, or left with no live owner), which wisp migrate resumes
	// rather than start another; nil for none. One cut short in its undo
	// isn't: wisp migrate --yes finishes that undo first.
	Run *run.Run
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
// plan and changes nothing. Each task moves in a run of the migrate
// workflow (migrateTask), which a Ctrl-C before its records move undoes,
// and which the next wisp migrate resumes when it was cut short; one cut
// short in its undo has its undo finished first (finishMigrateUndos), and
// its task moves in a fresh run. The task this runs in moves last, in the
// background (handOffMigrate).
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
	stuck := map[task.ID]run.Run{}
	if yes {
		// Before the lock, which their wisp _run waits for.
		if stuck, err = finishMigrateUndos(st); err != nil {
			return err
		}
		// Held until this returns; the detached run of your own task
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
	for i := range steps {
		if h, ok := stuck[steps[i].Worktrees[0].TaskID]; ok && steps[i].Skip == "" {
			steps[i].Skip = fmt.Sprintf("its migrate run %[1]s is being undone, and the undo didn't finish: wisp workflow show %[1]s", h.DisplayID)
		}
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

	// A Ctrl-C, hang-up or shutdown goes to the run in hand
	// (runForeground), and ends the migrate once that run stops: the
	// tasks after it, and your own, wait for the next wisp migrate.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(stop)
	interrupted := false
	stopped := func() bool { // once true, true for good
		select {
		case <-stop:
			interrupted = true
		default:
		}
		return interrupted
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
		if stopped() {
			return migrateStopped()
		}
		err := migrateTask(st, cfg, s, stopped)
		if errors.Is(err, errMigrateStopped) {
			return migrateStopped()
		}
		if err != nil {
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
	if stopped() {
		return migrateStopped()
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
		err := handOffMigrate(st, cfg, *ownStep, stopped)
		if errors.Is(err, errMigrateStopped) {
			return migrateStopped()
		}
		if err != nil {
			return err
		}
	}
	if failed > 0 {
		return errs.Quiet(errs.Internal) // each failure is said above
	}
	return nil
}

// finishMigrateUndos finishes each migrate run whose undo is under way,
// cancelled and then cut short or parked partway (Run.Undo), through the
// holder path (meetTaskHolder, finishUndo), saying so: the task is then
// as it was before the run, for a fresh one to move. One that doesn't
// finish says why, and is given back, by its task, for wisp migrate to
// skip.
func finishMigrateUndos(st *sqlite.Store) (map[task.ID]run.Run, error) {
	unfinished, err := run.Unfinished(st.DB)
	if err != nil {
		return nil, err
	}
	var undoing []run.Run
	for _, h := range unfinished {
		if h.Workflow == migrate.Name && h.Undo {
			undoing = append(undoing, h)
		}
	}
	sort.Slice(undoing, func(i, j int) bool { return undoing[i].Task < undoing[j].Task })
	by := currentActor(st)
	stuck := map[task.ID]run.Run{}
	for _, h := range undoing {
		id, err := task.ParseID(string(h.TaskID))
		if err != nil {
			return nil, err
		}
		if h.State == run.Parked {
			// meetTaskHolder refuses a parked run; wisp migrate resumes
			// its own, as it does one parked going forward.
			err = finishUndo(h)
		} else {
			_, err = meetTaskHolder(st, by, id)
		}
		if err != nil {
			var e *errs.Error
			if !errors.As(err, &e) || !e.Quiet { // a quiet one's child said why
				fmt.Fprintf(os.Stderr, "wisp: %s: %v\n", h.Task, err)
			}
			stuck[id] = h
		}
	}
	return stuck, nil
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
// the old layout, and each task whose migrate was cut short, with why any
// is skipped. statusOf gives the statuses of a task's live agents.
func migratePlan(st *sqlite.Store, cfg *config.Config, statusOf func(*task.Worktree) []string) ([]migrateStep, error) {
	return migratePlanNamed(st, cfg, statusOf, nil)
}

// migratePlanNamed is migratePlan with --name's renames, each
// <old>=<new>: <old> is a lone worktree (<repo>/<name>, or a name only one
// has) or an old task, which moves as the task <new>. A task's migrate
// cut short says how far it got (migrate.ProgressOf): its name, which
// --name can't change (a conflict), whether its records moved (Finish)
// and whether it stopped the session (Live).
func migratePlanNamed(st *sqlite.Store, cfg *config.Config, statusOf func(*task.Worktree) []string, names []string) ([]migrateStep, error) {
	all, err := task.List(st)
	if err != nil {
		return nil, err
	}
	unfinished, err := run.Unfinished(st.DB)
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
	recorded := map[int]string{} // the name a migrate cut short moves under, by step
	for _, id := range ids {
		members := byTask[id]
		var cut *run.Run
		var progress migrate.Progress
		// A run whose undo is under way moves nothing more: wisp migrate
		// --yes finishes its undo first (finishMigrateUndos), and the
		// task moves in a fresh run, under any name.
		if r, ok := unfinished[id.Qid()]; ok && r.Workflow == migrate.Name && !r.Undo {
			if progress, err = migrate.ProgressOf(r); err != nil {
				return nil, err
			}
			cut = &r
		}
		if progress.Moved {
			f := members[0].Folder
			steps = append(steps, migrateStep{Task: members[0].TaskName, Worktrees: members, From: f, To: f, Folder: f,
				Finish: true, Live: progress.Stopped, Run: cut})
			continue
		}
		old := false
		for _, m := range members {
			old = old || task.InOldLayout(cfg.TasksDir, m.Path)
		}
		if !old {
			continue
		}
		s := migrateStep{Worktrees: members, Task: oldName(members[0]), Run: cut}
		if cut != nil {
			s.Task = progress.Name
			recorded[len(steps)] = progress.Name
		}
		s.Live = progress.Stopped || runningSession(members[0]) != ""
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
		if r, ok := recorded[i]; ok && r != s.Task {
			return nil, errs.New(errs.Conflict, "%[1]s is moving as %[2]s, in a migrate cut short (run %[3]s), and --name gives %[4]s: "+
				"run wisp migrate again without --name for it, or wisp workflow cancel %[3]s first", s.name(), r, s.Run.DisplayID, s.Task)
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
		if !task.InOldLayout(cfg.TasksDir, m.Path) {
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
		if !worktree.SameWorktree(m.Path, to) {
			return false
		}
		found = true
	}
	return found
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

// migrateTask moves one task (s) in a run of the migrate workflow, here,
// in the foreground: the run a migrate cut short left (s.Run), resumed,
// or a new one. Before a run that hasn't moved the records it checks what
// the workflow doesn't (migrateReady). A check that fails starts nothing,
// and cancels a run cut short that has something to undo
// (cancelCutShort). Once the run is done it names each Claude Code you
// started yourself in the task's folder: it isn't wisp's to resume.
//
// stopped reports a Ctrl-C, hang-up or shutdown since wisp migrate
// began: one that comes while it checks the task stops it before the run
// starts (errMigrateStopped).
func migrateTask(st *sqlite.Store, cfg *config.Config, s migrateStep, stopped func() bool) error {
	if s.Skip != "" {
		return errors.New(s.Skip)
	}
	ctx := context.Background()
	e, err := newEngine(st, cfg, os.Stderr)
	if err != nil {
		return err
	}
	by := currentActor(st) // before its session, and the pane this may run in, goes
	var byHand []int
	sessionRan := false
	if !s.Finish {
		session, err := migrateReady(st, s)
		if err != nil && stopped() {
			// A Ctrl-C reaches the git and lsof the checks run too: their
			// failure is the Ctrl-C's, not a failed check to undo for.
			return errMigrateStopped
		}
		if err != nil {
			return cancelCutShort(ctx, e, s, err)
		}
		byHand = handStartedClaudes(s.From, session)
		sessionRan = session != ""
	}
	if stopped() {
		return errMigrateStopped
	}
	r := s.Run
	// A Ctrl-C from here until runForeground relays signals to the run
	// (its signal.Notify) reaches only wisp migrate's own channel: the run
	// isn't cancelled, and goes on to the end, and the migrate stops after
	// it, before the next task. The window is a database write long, and
	// missing it costs nothing: the task moves whole, as it would have a
	// moment earlier, and nothing is left half done.
	if r == nil {
		started, err := startRun(ctx, st, cfg, by, migrateBegin(s, sessionRan, nil))
		if err != nil {
			return err
		}
		r = &started
	}
	if _, err := runForeground(ctx, e, r.ID); err != nil {
		return err
	}
	for _, pid := range byHand {
		fmt.Printf("wisp: a Claude Code you started yourself runs in %s (pid %d); it isn't wisp's to resume: restart it in %s\n", s.From, pid, s.Folder)
	}
	return nil
}

// errMigrateStopped is migrateTask's error for a migrate stopped before
// the task's run started.
var errMigrateStopped = errors.New("wisp migrate was stopped")

// migrateStopped says wisp migrate stopped, on a Ctrl-C, hang-up or
// shutdown, and is its error: the tasks left wait for the next run.
func migrateStopped() error {
	fmt.Fprintln(os.Stderr, "wisp: stopped; run wisp migrate again to move the rest")
	return errs.Quiet(errs.Internal)
}

// migrateBegin is the start of s's run: the migrate workflow's one plan,
// with s's task, the name it moves under, the terminals to switch back to
// its session, and whether the session ran.
func migrateBegin(s migrateStep, sessionRan bool, clients []string) run.Begin {
	first := s.Worktrees[0]
	return run.Begin{Workflow: migrate.Name, Plan: migrate.Plan(), LockKey: string(first.TaskID), TaskID: first.TaskID.Qid(),
		Task: first.TaskName, Input: migrate.Input{TaskID: first.TaskID, Name: s.Task, Clients: clients, SessionRan: sessionRan}}
}

// migrateReady checks, before s's run, what the workflow doesn't, and
// gives the name of the task's running session ("" for none):
//   - git can follow the move: each worktree's repo can be found, from
//     where it is, where a migrate cut short moved it, or the records
//     (migrateRepoDir);
//   - the move is a rename on one disk;
//   - when its session runs, no agent in it is mid-turn or waiting on
//     you, again now: an earlier task's move took time (readySession).
//
// A running session of the task's name with no tag of its id, made
// before sessions were tagged, is tagged with it, so the run stops it as
// the task's (it would be a conflict otherwise).
func migrateReady(st *sqlite.Store, s migrateStep) (string, error) {
	first := s.Worktrees[0]
	for _, m := range s.Worktrees {
		if migrateRepoDir(st, m, s) == "" && (worktree.IsLinked(m.Path) || worktree.IsLinked(s.newPath(m))) {
			return "", fmt.Errorf("can't find the %s repo of %s, so git couldn't follow its move; run wisp migrate from inside that repo", m.RepoName, m.Path)
		}
	}
	if err := sameDisk(s.From, s.To); err != nil {
		return "", err
	}
	return readySession(st, first)
}

// readySession is migrateReady's check of the task first is in, which
// wisp workflow resume runs too (RunRunner): when its session runs, no
// agent in it is mid-turn or waiting on you, and a session of its name
// with no tag is tagged with its id. It gives the session's name, "" for
// none.
func readySession(st *sqlite.Store, first *task.Worktree) (string, error) {
	session := runningSession(first)
	if session == "" {
		return "", nil
	}
	if reason := agentSkip(liveAgentStatuses(st)(first)); reason != "" {
		return "", errors.New(reason)
	}
	if err := tagIfUntagged(session, first.TaskID); err != nil {
		return "", err
	}
	return session, nil
}

// cancelCutShort returns err, a check before s's run that failed. A run
// cut short that has something to undo (undoable) is cancelled first
// (CancelParked), which undoes it: its folder goes back and its session
// starts again, so the task is as it was before it. One with nothing to
// undo stays parked, with the name it moves under, for the next wisp
// migrate.
func cancelCutShort(ctx context.Context, e *run.Engine, s migrateStep, err error) error {
	if s.Run == nil || !undoable(*s.Run) {
		return err
	}
	if _, cerr := e.CancelParked(ctx, s.Run.ID); cerr != nil {
		return fmt.Errorf("%w; and undoing the migrate cut short (run %s): %v", err, s.Run.DisplayID, cerr)
	}
	return err
}

// undoable reports whether r, a migrate run cut short before its records
// moved, did something a cancel would undo: its stop stopped the session
// (migrate.Progress.Stopped) or was cut short partway, or its move began.
func undoable(r run.Run) bool {
	if p, err := migrate.ProgressOf(r); err != nil || p.Stopped {
		return true // a run it can't read is undone, as before
	}
	for _, a := range r.Activities {
		switch {
		case a.Name == "stop" && a.State == activity.Started:
			return true
		case a.Name == "move" && a.State != activity.Pending:
			return true
		}
	}
	return false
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

// migrateRepoDir is a worktree's main checkout, from where it is or where
// a run cut short moved it, or from the records.
func migrateRepoDir(st *sqlite.Store, w *task.Worktree, s migrateStep) string {
	for _, p := range []string{w.Path, s.newPath(w)} {
		if worktree.IsLinked(p) {
			if dir := repo.MainCheckout(context.Background(), p); dir != "" {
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
	if id, _ := statusreport.SessionTask(st.DB, sessionTagOf(name)); id != "" {
		return id
	}
	if t, _ := findTask(st, name); t != nil {
		return t.ID
	}
	return ""
}

// handOffMigrate moves the task this runs in: stopping its session would
// stop this process, so a detached wisp _run runs its migrate (detach),
// once this wisp migrate has let go of the migrate lock. Its checks run
// here first (migrateReady). A new run switches this terminal away first,
// and its rebuild switches it back once the session runs again; a run cut
// short whose stop is still to do switches away the terminals on the
// session itself. A Ctrl-C while its checks run (stopped) stops it
// before anything starts (errMigrateStopped).
func handOffMigrate(st *sqlite.Store, cfg *config.Config, s migrateStep, stopped func() bool) error {
	session, err := migrateReady(st, s)
	if stopped() {
		return errMigrateStopped // a Ctrl-C while it checked: nothing started
	}
	if err != nil {
		return err
	}
	for _, pid := range handStartedClaudes(s.From, session) {
		fmt.Printf("wisp: a Claude Code you started yourself runs in %s (pid %d); it isn't wisp's to resume: restart it in %s\n", s.From, pid, s.Folder)
	}
	r := s.Run
	var clients []string
	if r == nil {
		e, err := newEngine(st, cfg, os.Stderr)
		if err != nil {
			return err
		}
		by := currentActor(st) // before this terminal goes
		if client, err := tmux.DisplayMessage("", "#{client_name}"); err == nil && client != "" {
			if err := tmux.SwitchToLast(""); err != nil {
				return errs.New(errs.Internal, "couldn't switch away from %s to move it (%w); run wisp migrate from outside it", s.name(), err)
			}
			clients = []string{client}
		}
		started, err := startRun(context.Background(), st, cfg, by, migrateBegin(s, session != "", clients))
		if err == nil {
			err = e.Release(started.ID)
		}
		if err != nil {
			switchBack(clients, session)
			return err
		}
		r = &started
	}
	if err := detach(*r); err != nil {
		switchBack(clients, session)
		return err
	}
	fmt.Printf("wisp: moving %s in the background; your terminal comes back to it (log: %s)\n", s.name(), runsLog())
	return nil
}

// switchBack switches clients back to session, when the hand-off they
// were switched away for failed. The error that matters is the
// hand-off's.
func switchBack(clients []string, session string) {
	for _, c := range clients {
		if session != "" {
			_ = tmux.SwitchClient(c, tmux.SessionTarget(session))
		}
	}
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
