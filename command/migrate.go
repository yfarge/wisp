package command

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wisp/config"
	"wisp/event"
	"wisp/restore"
	"wisp/session"
	"wisp/status"
	"wisp/store"
	"wisp/task"
	"wisp/tmux"
	"wisp/worktree"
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

const migrateUsage = "usage: wisp migrate [--yes]"

// RunMigrate is `wisp migrate [--yes]`: it moves every lone worktree and
// task from the old layout into tasks_dir. Without --yes it prints the
// plan and changes nothing. Each step can be cut short anywhere and the
// next run finishes it; see migrateOne.
func RunMigrate(args []string) {
	args, yes := takeFlag(args, "--yes")
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, migrateUsage)
		os.Exit(1)
	}
	refuseAgent("migrate tasks")
	st := openStore()
	defer st.Close()
	cfg := loadConfig()
	steps, err := migratePlan(st, cfg, liveAgentStatuses(st))
	if err != nil {
		fatal("%v", err)
	}
	trash := oldTrashEntries(cfg)
	if len(steps) == 0 && len(trash) == 0 {
		fmt.Println("wisp: nothing to migrate")
		all, _ := task.List(st)
		printUnmanaged(cfg, unmanagedOld(cfg, all))
		if cfg.OldRoot != "" {
			fmt.Printf("wisp: delete worktree_dir from %s\n", configPath())
		}
		return
	}
	own := ownTaskID(st)
	printPlan(cfg, steps, own, trash)
	if !yes {
		all, _ := task.List(st)
		printUnmanaged(cfg, unmanagedOld(cfg, all))
		fmt.Println("wisp: wisp migrate --yes moves them")
		return
	}

	cwd, _ := os.Getwd()
	var ownStep *migrateStep
	failed, skipped := 0, 0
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
			fmt.Printf("wisp: moved %s to %s\n", s.name(), s.To)
		}
		if cwd == s.From || insideDir(cwd, s.From) {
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
		spawnMigrate(*ownStep)
	}
	if failed > 0 {
		os.Exit(1)
	}
}

// isOwn reports whether a step stops the session this runs in (own is
// that task's id).
func isOwn(s migrateStep, own string) bool {
	return own != "" && !s.Finish && s.Worktrees[0].TaskID == own
}

// newPathOf is where a path inside the step's folder goes.
func (s migrateStep) newPathOf(p string) string { return task.MovePath(p, s.From, s.To) }

// printPlan says what migrate moves, and what it skips and why.
func printPlan(cfg *config.Config, steps []migrateStep, own string, trash []string) {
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

func configPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "wisp", "config.toml")
}

// migratePlan lists what migrate moves: each lone worktree and task from
// the old layout, and each task whose move a run cut short, with why any
// is skipped. statusOf gives the statuses of a task's live agents.
func migratePlan(st *store.Store, cfg *config.Config, statusOf func(*task.Worktree) []string) ([]migrateStep, error) {
	all, err := task.List(st)
	if err != nil {
		return nil, err
	}
	byTask := map[string][]*task.Worktree{}
	var ids []string
	for _, w := range all {
		if _, ok := byTask[w.TaskID]; !ok {
			ids = append(ids, w.TaskID)
		}
		byTask[w.TaskID] = append(byTask[w.TaskID], w)
	}
	var steps []migrateStep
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
		first := members[0]
		s := migrateStep{Worktrees: members}
		if first.InTask {
			s.Task, s.From = first.TaskName, first.Folder
			s.To = filepath.Join(cfg.TasksDir, s.Task)
			s.Folder = s.To
		} else {
			s.Task, s.From = first.Name, first.Path
			s.Folder = filepath.Join(cfg.TasksDir, s.Task)
			s.To = filepath.Join(s.Folder, first.RepoName)
		}
		s.Live = ms.Rebuild || runningSession(first) != ""
		s.Skip = migrateSkip(st, cfg, s, statusOf)
		steps = append(steps, s)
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
		var repos, names []string
		lone := true
		for _, i := range idx {
			w := steps[i].Worktrees[0]
			lone = lone && !w.InTask
			repos = append(repos, w.RepoName)
			names = append(names, steps[i].name())
		}
		sort.Strings(repos)
		sort.Strings(names)
		msg := fmt.Sprintf("%s would become one task called %s: rename one first", strings.Join(names, " and "), name)
		if lone {
			msg = fmt.Sprintf("%s worktrees called %s (in %s) would become one task: rename one first", count(len(idx)), name, strings.Join(repos, ", "))
		}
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

func count(n int) string {
	if n == 2 {
		return "two"
	}
	return strconv.Itoa(n)
}

// migrateSkip says why a step can't move now, or "".
func migrateSkip(st *store.Store, cfg *config.Config, s migrateStep, statusOf func(*task.Worktree) []string) string {
	first := s.Worktrees[0]
	statuses := statusOf(first)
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
	for _, m := range s.Worktrees {
		if !isOldLayout(cfg, m) {
			return fmt.Sprintf("%s is in %s already, and the rest of its task isn't; move it by hand", m.Path, cfg.TasksDir)
		}
		if worktree.IsMainCheckout(m.Path) {
			return fmt.Sprintf("%s is a repository's main checkout, not a worktree, and wisp doesn't move repositories: move it somewhere else yourself, and wisp migrate then moves only its record (wisp remove forgets it)", m.Path)
		}
		if first.InTask && !insideDir(m.Path, s.From) {
			return fmt.Sprintf("its %s worktree, %s, is outside its folder %s", m.RepoName, m.Path, s.From)
		}
	}
	if t, _ := findTask(st, s.Task); t != nil && t.ID != first.TaskID {
		return fmt.Sprintf("a task called %s already exists: rename one first", s.Task)
	}
	if isRepoName(st, s.Task) {
		return fmt.Sprintf("%s is a repo's name, which a task can't have: rename it first", s.Task)
	}
	if reason := destinationTaken(s); reason != "" {
		return reason
	}
	if s.Task != first.SessionName() && tmux.SessionExists(s.Task) && tmux.SessionOption(s.Task, "@ws_session") != first.TaskID {
		return fmt.Sprintf("a tmux session called %s is running", s.Task)
	}
	return ""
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
		p = realPath(p)
		if p == realPath(filepath.Join(from, ".git")) || p == realPath(filepath.Join(to, ".git")) {
			return true
		}
	}
	return false
}

// runningSession is the name of a task's running session, "" when it
// isn't running: the one tagged with its id, or one of its name that
// isn't another's.
func runningSession(w *task.Worktree) string {
	if s := tmux.SessionWithID(w.TaskID); s != "" {
		return s
	}
	if name := w.SessionName(); tmux.SessionExists(name) {
		if id := tmux.SessionOption(name, "@ws_session"); id == "" || id == w.TaskID {
			return name
		}
	}
	return ""
}

// liveAgentStatuses gives the statuses of a task's agents in panes tmux
// has now: a status left on a pane that's gone means nothing.
func liveAgentStatuses(st *store.Store) func(*task.Worktree) []string {
	live, _ := tmux.ListPanes()
	return func(w *task.Worktree) []string {
		panes, _ := status.SessionPanes(st, w.TaskID)
		var out []string
		for _, p := range panes {
			if p.Status != status.None && isLive(status.Resume{PaneID: p.ID, TmuxPane: p.TmuxPane}, live) {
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
//  1. If its session runs, mark the task to be rebuilt (in wisp.db), save
//     its snapshot and stop it. Cut short here, the next run sees the mark
//     and rebuilds it once moved.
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
func migrateOne(st *store.Store, cfg *config.Config, s migrateStep) error {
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

// migrateMove is migrateOne's steps 1 to 4.
func migrateMove(st *store.Store, cfg *config.Config, s migrateStep, clients *[]string) error {
	first := s.Worktrees[0]
	actor := currentActor(st) // before its session, and the pane this may run in, goes
	oldSession := first.SessionName()

	var byHand []int
	if name := runningSession(first); name != "" {
		if err := task.SetMigrateRebuild(st, first.TaskID); err != nil {
			return err
		}
		captureSnapshots(st, processes())
		byHand = handStartedClaudes(s.From, name)
		for _, c := range clientsOn(name) {
			switchAway(c)
			*clients = append(*clients, c)
		}
		if err := tmux.KillSession(name); err != nil {
			return fmt.Errorf("stopping its session: %v", err)
		}
	} else {
		byHand = handStartedClaudes(s.From, "")
	}

	// The repos, found before the move while git still knows the old place.
	repoDirs := map[string]string{}
	for _, m := range s.Worktrees {
		repoDirs[m.ID] = migrateRepoDir(st, m, s)
	}
	moved, err := moveFolder(s.From, s.To)
	if err != nil {
		return err
	}
	for _, m := range s.Worktrees {
		to := s.newPath(m)
		if repoDirs[m.ID] == "" || !worktree.IsLinked(to) {
			continue // gone, or a folder git doesn't know
		}
		out, err := exec.Command("git", "-C", repoDirs[m.ID], "worktree", "repair", to).CombinedOutput()
		if err == nil {
			continue
		}
		msg := strings.TrimSpace(string(out))
		if !moved {
			return fmt.Errorf("git couldn't follow the move of %s to %s: %s", m.Path, to, msg)
		}
		if os.Rename(s.To, s.From) != nil {
			return fmt.Errorf("git couldn't follow the move of %s to %s, and it couldn't be moved back: %s; run wisp migrate again", m.Path, to, msg)
		}
		for _, back := range s.Worktrees {
			if repoDirs[back.ID] != "" {
				exec.Command("git", "-C", repoDirs[back.ID], "worktree", "repair", back.Path).Run()
			}
		}
		if s.Folder != s.To {
			os.Remove(s.Folder) // made for the move; only when empty
		}
		return fmt.Errorf("git couldn't follow the move of %s, so it's back where it was: %s", m.Path, msg)
	}
	// A lone worktree's repo folder in the old root, once empty.
	if !first.InTask && insideDir(filepath.Dir(s.From), cfg.OldRoot) {
		os.Remove(filepath.Dir(s.From))
	}

	transcripts := sessionTranscripts(st, first.TaskID)
	linkClaudeProjects(transcripts, s.From, s.Folder)
	if s.To != s.Folder {
		linkClaudeProjects(transcripts, s.From, s.To) // agents that ran in a repo's window
	}

	m := task.Move{Name: s.Task, From: s.From, To: s.To, Folder: s.Folder, AgentWindow: agentWindow(cfg)}
	if !first.InTask {
		m.Repo = first.RepoName
	}
	e := event.Event{Kind: event.Migrated, Task: s.Task, TaskID: first.TaskID, Actor: actor,
		Detail: map[string]any{"from": oldSession, "from_folder": s.From, "to_folder": s.To}}
	if err := task.Migrate(st, first.TaskID, m, e); err != nil {
		return fmt.Errorf("moved %s to %s, but not its records: %v; run wisp migrate again", s.From, s.To, err)
	}
	for _, pid := range byHand {
		fmt.Printf("wisp: a Claude Code you started yourself runs in %s (pid %d); it isn't wisp's to resume: restart it in %s\n", s.From, pid, s.Folder)
	}
	return nil
}

// migrateFinish is migrateOne's step 5: the task's settings, its session
// if migrate stopped it, and the terminals that were on it.
func migrateFinish(st *store.Store, cfg *config.Config, taskID string, clients []string) error {
	t, err := task.GetTask(st, taskID)
	if err != nil {
		return err
	}
	members, err := task.Members(st, taskID)
	if err != nil {
		return err
	}
	writeTaskSettings(cfg, t.Folder)
	ms, err := task.GetMigrateState(st, taskID)
	if err != nil {
		return err
	}
	if ms.Rebuild && len(members) > 0 && runningSession(members[0]) == "" {
		if gone := goneWorktrees(members); gone != "" {
			fmt.Printf("wisp: %s's session isn't started again: the worktree of %s is gone\n", t.Name, gone)
		} else {
			row, _ := session.Get(st, taskID)
			recs := loadRecords(st, []string{taskID})
			starts, err := buildSession(st, cfg, members, row.Snapshot, recs)
			startAgents(st, starts, &summary{})
			if err != nil {
				return fmt.Errorf("moved, but starting its session again: %v; run wisp migrate again", err)
			}
			tagPanes(st, t.Name)
		}
	}
	if tmux.SessionExists(t.Name) {
		for _, c := range clients {
			tmux.Run("switch-client", "-c", c, "-t", tmux.SessionTarget(t.Name))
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
func migrateRepoDir(st *store.Store, w *task.Worktree, s migrateStep) string {
	for _, p := range []string{w.Path, s.newPath(w)} {
		if worktree.IsLinked(p) {
			if dir := mainCheckout(p); dir != "" {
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
	out, err := tmux.Output("list-clients", "-t", tmux.SessionTarget(session), "-F", "#{client_name}")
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
	if tmux.Run("switch-client", "-c", client, "-l") != nil {
		tmux.Run("switch-client", "-c", client, "-n")
	}
}

// handStartedClaudes lists the Claude Codes running in dir or below that
// aren't under the panes of session (whose agents migrate resumes): a
// Claude you started yourself isn't wisp's to resume.
var handStartedClaudes = func(dir, session string) []int {
	procs := processes()
	panes := map[int]bool{}
	if session != "" {
		out, _ := tmux.Output("list-panes", "-s", "-t", tmux.SessionTarget(session), "-F", "#{pane_pid}")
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
		if restore.IsClaude(strings.Fields(p.Args)) && !underPane(p.PID) {
			pids = append(pids, strconv.Itoa(p.PID))
		}
	}
	if len(pids) == 0 {
		return nil
	}
	// lsof fails for any pid that has exited meanwhile, and still lists
	// the rest.
	out, _ := exec.Command("lsof", "-a", "-d", "cwd", "-p", strings.Join(pids, ","), "-Fpn").Output()
	var found []int
	pid := 0
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "p"):
			pid, _ = strconv.Atoi(line[1:])
		case strings.HasPrefix(line, "n") && pid > 0:
			if cwd := line[1:]; realPath(cwd) == realPath(dir) || insideDir(realPath(cwd), realPath(dir)) {
				found = append(found, pid)
			}
		}
	}
	return found
}

// ownTaskID is the id of the task whose session this runs in, "" outside
// one.
func ownTaskID(st *store.Store) string {
	name := tmux.CurrentSession()
	if name == "" {
		return ""
	}
	if id := tmux.SessionOption(name, "@ws_session"); id != "" {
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
func spawnMigrate(s migrateStep) {
	args := []string{"_migrate", s.Worktrees[0].TaskID}
	if client, err := tmux.Output("display-message", "-p", "#{client_name}"); err == nil && client != "" {
		if err := tmux.SwitchToLast(); err != nil {
			fatal("couldn't switch away from %s to move it (%v); run wisp migrate from outside it", s.name(), err)
		}
		args = append(args, client)
	}
	if err := os.MkdirAll(filepath.Dir(migrateLog()), 0o700); err != nil {
		fatal("%v", err)
	}
	logFile, err := os.OpenFile(migrateLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fatal("%v", err)
	}
	defer logFile.Close()
	cmd := exec.Command(exe(), args...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	// A session of its own, so it outlives the tmux session it stops.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		fatal("starting the move of %s: %v", s.name(), err)
	}
	cmd.Process.Release()
	fmt.Printf("wisp: moving %s in the background; your terminal comes back to it (log: %s)\n", s.name(), migrateLog())
}

// RunMigrateTask is the internal `_migrate <task id> [client…]`: migrate's
// move of the task it ran in, detached. Nobody watches its log, so a
// failure also shows in tmux, and the terminals go back to the task.
func RunMigrateTask(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wisp _migrate <task id> [client…]")
		os.Exit(1)
	}
	id, clients := args[0], args[1:]
	fmt.Printf("%s migrating %s\n", time.Now().Format(time.RFC3339), id)
	st := openStore()
	defer st.Close()
	cfg := loadConfig()
	back := func() {
		w, err := task.Members(st, id)
		if err != nil || len(w) == 0 {
			return
		}
		if name := runningSession(w[0]); name != "" {
			for _, c := range clients {
				tmux.Run("switch-client", "-c", c, "-t", tmux.SessionTarget(name))
			}
		}
	}
	onFatal = func(msg string) {
		back()
		tmux.Run("display-message", "-d", "0", fmt.Sprintf("wisp: couldn't migrate: %s (log: %s)", msg, migrateLog()))
	}
	steps, err := migratePlan(st, cfg, liveAgentStatuses(st))
	if err != nil {
		fatal("%v", err)
	}
	for _, s := range steps {
		if s.Worktrees[0].TaskID != id {
			continue
		}
		s.Clients = clients
		if err := migrateOne(st, cfg, s); err != nil {
			fatal("%s: %v", s.name(), err)
		}
		fmt.Printf("wisp: moved %s to %s\n", s.name(), s.To)
		return
	}
	back()
	fmt.Println("wisp: nothing to move")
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
