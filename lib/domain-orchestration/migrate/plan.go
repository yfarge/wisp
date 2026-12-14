package migrate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-orchestration/resume"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	statusreport "wisp/lib/domain-status/report"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/trash"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Step is one task wisp migrate moves: a lone worktree or a task from the
// old layout, or a task whose migrate was cut short.
type Step struct {
	TaskID task.ID
	Task   string // the task's name after the move
	// OldName is how the step names what it moves: the old session's name
	// (backend/feat for a lone worktree).
	OldName  string
	From, To string // the old folder (lone worktree or task folder) and the new task folder or worktree
	// Folder is the task's folder after the move: To, or for a lone
	// worktree the task folder To is in.
	Folder string
	Skip   string // why it's skipped, "" to move
	Live   bool   // its session is running, or ran until a migrate cut short stopped it
	// Finish: a migrate cut short moved the records already; the task's
	// settings and session are left to do.
	Finish bool
	// Renamed: it moves under another name than its own (--name, or the
	// name a migrate cut short moves it under).
	Renamed bool
	// Own: it stops the session the caller runs in, so it moves last.
	Own bool
	// Run is the task's migrate run that was cut short going forward
	// (parked, or left with no live owner), which wisp migrate resumes
	// rather than start another; nil for none.
	Run *run.Run
	// Going is the task's migrate run that is under way (Deps.Going),
	// forward or undoing, which wisp migrate follows to its end rather
	// than start, resume or undo one; nil for none. It is never cut
	// short, and nothing skips it.
	Going *run.Run
	// Undoing is the display id of the task's migrate run whose undo is
	// under way, cut short or parked partway: wisp migrate --yes finishes
	// that undo first, and the task moves in a fresh run.
	Undoing string

	worktrees []*task.Worktree // its records, as they are now
}

// Moves are what wisp migrate moves (Steps), the warnings its --name
// flags gave, and the old layout's leftovers: the old trash's entries,
// which move into the trash, and what in the old root wisp doesn't manage.
type Moves struct {
	Steps     []Step
	Warnings  []string
	Trash     []string
	Unmanaged []string
}

// TrashDir is where the old trash's entries move: the trash in the tasks
// folder (trash.Dirs).
func (c Config) TrashDir() string { return trash.Dirs(c.Task.TasksDir, c.Worktree.OldRoot)[0] }

// PlanMoves lists what migrate moves, read through st: each lone
// worktree and task from the old layout, and each task whose migrate was
// cut short, with why any is skipped, and names, --name's renames, each
// <old>=<new>: <old> is a lone worktree (<repo>/<name>, or a name only one
// has) or an old task, which moves as the task <new>. A task's migrate
// cut short says how far it got (ProgressOf): its name, which --name
// can't change (a conflict), whether its records moved (Finish) and
// whether it stopped the session (Live). The task of the session ctx's
// caller runs in (session.CallerOf) is Own. Two steps that would become
// one task are both skipped: migrate asks rather than merge.
func PlanMoves(ctx context.Context, d Deps, names []string) (Moves, error) {
	return planMoves(ctx, d, names, liveAgentStatuses(d.Store))
}

// planMoves is PlanMoves, with statusOf giving the statuses of a task's
// live agents.
func planMoves(ctx context.Context, d Deps, names []string, statusOf func(*task.Worktree) []string) (Moves, error) {
	st, cfg := d.Store, d.Config
	all, err := task.List(st)
	if err != nil {
		return Moves{}, err
	}
	unfinished, err := run.Unfinished(st.DB)
	if err != nil {
		return Moves{}, err
	}
	byTask := map[task.ID][]*task.Worktree{}
	var ids []task.ID
	for _, w := range all {
		if _, ok := byTask[w.TaskID]; !ok {
			ids = append(ids, w.TaskID)
		}
		byTask[w.TaskID] = append(byTask[w.TaskID], w)
	}
	var steps []Step
	recorded := map[int]string{} // the name a migrate cut short moves under, by step
	for _, id := range ids {
		members := byTask[id]
		var cut, going *run.Run
		var progress Progress
		undoing := ""
		// A run whose undo is under way moves nothing more: wisp migrate
		// --yes finishes its undo first, and the task moves in a fresh
		// run, under any name. A run under way, either way, is followed.
		if r, ok := unfinished[id.Qid()]; ok && r.Workflow == Name {
			if d.going(r) {
				going = &r
			}
			if r.Undo {
				undoing = r.DisplayID
			} else {
				if progress, err = ProgressOf(r); err != nil {
					return Moves{}, err
				}
				cut = &r
			}
		}
		// Each field read of members[0] is the task's, not its worktree's
		// (its id, its name, its session), so which comes first doesn't
		// matter; task.List gives a task only with a member.
		first := members[0]
		resume := cut
		if going != nil {
			resume = nil
		}
		if progress.Moved {
			f := first.Folder
			steps = append(steps, Step{TaskID: id, Task: first.TaskName, OldName: first.TaskName, From: f, To: f, Folder: f,
				Finish: true, Live: progress.Stopped, Run: resume, Going: going, worktrees: members})
			continue
		}
		old := false
		for _, m := range members {
			old = old || task.InOldLayout(cfg.Task.TasksDir, m.Path)
		}
		if !old {
			continue
		}
		s := Step{TaskID: id, worktrees: members, Task: oldName(first), OldName: first.SessionName(), Run: resume, Going: going, Undoing: undoing}
		if cut != nil {
			s.Task = progress.Name
			recorded[len(steps)] = progress.Name
		}
		s.Live = progress.Stopped || runningSession(first) != ""
		steps = append(steps, s)
	}
	m := Moves{}
	if m.Warnings, err = applyNames(st, steps, names); err != nil {
		return Moves{}, err
	}
	for i := range steps {
		s := &steps[i]
		if s.Finish {
			continue
		}
		s.place(cfg)
		s.Renamed = s.Task != oldName(s.worktrees[0])
		if r, ok := recorded[i]; ok && r != s.Task && s.Going != nil {
			return Moves{}, errs.New(errs.Conflict, "%s is moving as %s, in migrate run %s, under way, and --name gives %s: "+
				"run wisp migrate again without --name for it", s.OldName, r, s.Going.DisplayID, s.Task)
		}
		if r, ok := recorded[i]; ok && r != s.Task {
			return Moves{}, errs.New(errs.Conflict, "%[1]s is moving as %[2]s, in a migrate cut short (run %[3]s), and --name gives %[4]s: "+
				"run wisp migrate again without --name for it, or wisp workflow cancel %[3]s first", s.OldName, r, s.Run.DisplayID, s.Task)
		}
		if s.Going != nil {
			continue
		}
		skip, err := skipOf(st, cfg, *s, statusOf)
		if err != nil {
			return Moves{}, err
		}
		s.Skip = skip
	}
	sameName(steps)
	sort.SliceStable(steps, func(i, j int) bool {
		if steps[i].Task != steps[j].Task {
			return steps[i].Task < steps[j].Task
		}
		return steps[i].From < steps[j].From
	})
	own := ownTask(ctx, st)
	for i := range steps {
		steps[i].Own = own != "" && !steps[i].Finish && steps[i].TaskID == own
	}
	m.Steps = steps
	m.Trash = oldTrashEntries(cfg)
	m.Unmanaged = unmanagedOld(cfg, all)
	return m, nil
}

// Unmanaged lists what's in the old root that wisp doesn't manage, read
// through st (unmanagedOld).
func Unmanaged(st *sqlite.Store, cfg Config) ([]string, error) {
	all, err := task.List(st)
	if err != nil {
		return nil, err
	}
	return unmanagedOld(cfg, all), nil
}

// sameName skips each pair of steps that would become one task, saying
// which and how to rename one.
func sameName(steps []Step) {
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
		sort.Slice(idx, func(a, b int) bool { return steps[idx[a]].OldName < steps[idx[b]].OldName })
		var repos, olds []string
		lone := true
		for _, i := range idx {
			w := steps[i].worktrees[0]
			lone = lone && !w.InTask
			repos = append(repos, w.RepoName)
			olds = append(olds, steps[i].OldName)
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
func (s *Step) place(cfg Config) {
	first := s.worktrees[0]
	s.Folder = filepath.Join(cfg.Task.TasksDir, s.Task)
	if first.InTask {
		s.From, s.To = first.Folder, s.Folder
	} else {
		s.From, s.To = first.Path, filepath.Join(s.Folder, first.RepoName)
	}
}

// newPath is where a worktree's folder goes.
func (s Step) newPath(w *task.Worktree) string { return task.MovePath(w.Path, s.From, s.To) }

// nameKey is how --name names what a step moves: <repo>/<name> for a lone
// worktree, the task's name for a task.
func nameKey(w *task.Worktree) string {
	if w.InTask {
		return w.TaskName
	}
	return w.Qualified()
}

// rerunWith is the flag that would move a step under another name.
func rerunWith(s Step) string {
	w := s.worktrees[0]
	suggested := oldName(w) + "-task"
	if !w.InTask {
		suggested = w.Name + "-" + w.RepoName
	}
	return fmt.Sprintf("rerun with --name %s=%s", nameKey(w), suggested)
}

// applyNames gives the steps --name names their new task names. A --name
// that names nothing to migrate is ignored with a warning, which it
// gives: a rerun with the same flags must go on once an earlier run
// moved what it names.
func applyNames(st *sqlite.Store, steps []Step, names []string) ([]string, error) {
	var warnings []string
	for _, n := range names {
		key, to, ok := strings.Cut(n, "=")
		if !ok || key == "" || to == "" {
			return nil, fmt.Errorf("--name %s: give it as <old>=<new>", n)
		}
		var found []int
		for i, s := range steps {
			if s.Finish {
				continue
			}
			w := s.worktrees[0]
			if nameKey(w) == key || (!strings.Contains(key, "/") && !w.InTask && w.Name == key) {
				found = append(found, i)
			}
		}
		switch len(found) {
		case 0:
			if m := movedAs(st, key, to); m != "" {
				warnings = append(warnings, fmt.Sprintf("wisp: warning: %s was already moved as %s; ignoring --name %s", key, m, n))
			} else {
				warnings = append(warnings, fmt.Sprintf("wisp: warning: nothing to migrate is called %s; ignoring --name %s", key, n))
			}
		case 1:
			steps[found[0]].Task = to
		default:
			var keys []string
			for _, i := range found {
				keys = append(keys, nameKey(steps[i].worktrees[0])+"="+to)
			}
			return nil, fmt.Errorf("--name %s: more than one is called %s; use one of --name %s", n, key, strings.Join(keys, ", --name "))
		}
	}
	return warnings, nil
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

// skipOf says why a step can't move now, or "" when it can. statusOf
// gives the statuses of a task's live agents. Its error is a failed
// lookup.
func skipOf(st *sqlite.Store, cfg Config, s Step, statusOf func(*task.Worktree) []string) (string, error) {
	first := s.worktrees[0]
	if reason := agentSkip(statusOf(first)); reason != "" {
		return reason, nil
	}
	for _, m := range s.worktrees {
		if !task.InOldLayout(cfg.Task.TasksDir, m.Path) {
			return fmt.Sprintf("%s is in %s already, and the rest of its task isn't; move it by hand", m.Path, cfg.Task.TasksDir), nil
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
	if t, _ := task.FindTask(st, s.Task); t != nil && t.ID != first.TaskID {
		return fmt.Sprintf("a task called %s already exists: rename one first; %s", s.Task, rerunWith(s)), nil
	}
	if isRepo, err := worktree.InRepo(st.DB, s.Task); err != nil {
		return "", err
	} else if isRepo {
		return fmt.Sprintf("%s is a repo's name, which a task can't have: rename it first; %s", s.Task, rerunWith(s)), nil
	}
	if reason := destinationTaken(s); reason != "" {
		return reason, nil
	}
	if s.Task != first.SessionName() && tmux.SessionExists(s.Task) && !session.TagNames(session.TagOf(s.Task), first.TaskID.Qid()) {
		return fmt.Sprintf("a tmux session called %s is running", s.Task), nil
	}
	return "", nil
}

// destinationTaken says what's in the way at the step's destination: a
// folder that isn't this step's own, half-moved by a run cut short.
// Nothing there is overwritten or merged into.
func destinationTaken(s Step) string {
	if lexists(s.To) && (lexists(s.From) || !movedHereAll(s)) {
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

// movedHereAll reports whether the folder at the step's destination is
// its own, moved there by a run cut short before git or the records
// followed: each worktree there is the one git knows as the step's.
func movedHereAll(s Step) bool {
	found := false
	for _, m := range s.worktrees {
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
// isn't running (session.RunningOf).
func runningSession(w *task.Worktree) string {
	return session.RunningOf(w.TaskID.Qid(), w.SessionName())
}

// liveAgentStatuses gives the statuses of a task's agents in panes tmux
// has now: a status left on a pane that's gone means nothing.
func liveAgentStatuses(st *sqlite.Store) func(*task.Worktree) []string {
	isLive := resume.Deps{Store: st}.LiveTest()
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

// ownTask is the id of the task whose session ctx's caller runs in
// (session.CallerOf), "" outside one.
func ownTask(ctx context.Context, st *sqlite.Store) task.ID {
	name := session.CallerOf(ctx).Session
	if name == "" {
		return ""
	}
	if id, _ := statusreport.SessionTask(st.DB, session.TagOf(name)); id != "" {
		return id
	}
	if t, err := task.FindTask(st, name); err == nil && t != nil {
		return t.ID
	}
	return ""
}

// oldTrashEntries lists what's in the old root's trash.
func oldTrashEntries(cfg Config) []string {
	old := cfg.Worktree.OldRoot
	if old == "" || filepath.Clean(old) == filepath.Clean(cfg.Task.TasksDir) {
		return nil
	}
	dir := filepath.Join(old, ".trash")
	es, _ := os.ReadDir(dir)
	var out []string
	for _, e := range es {
		if e.Name() != ".lock" {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// MoveOldTrash moves the old trash's entries into the trash (TrashDir),
// for the purge to delete, under a new name when one is taken. It gives
// how many moved, and the first move that failed. It checks nothing: the
// caller checks task/migrate.
func MoveOldTrash(cfg Config) (int, error) {
	entries := oldTrashEntries(cfg)
	if len(entries) == 0 {
		return 0, nil
	}
	dir := cfg.TrashDir()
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
	return n, first
}

// unmanagedOld lists what's in the old root that wisp doesn't manage: no
// record's worktree or task folder, nor the trash. In a repo's folder
// (old/backend) it's the entries that aren't worktrees.
func unmanagedOld(cfg Config, all []*task.Worktree) []string {
	old := cfg.Worktree.OldRoot
	if old == "" {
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
	entries, _ := os.ReadDir(old)
	var out []string
	for _, e := range entries {
		p := filepath.Join(old, e.Name())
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
