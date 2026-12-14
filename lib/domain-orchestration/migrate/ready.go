package migrate

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// ready checks, before s's run, what the workflow's activities can't
// once the folder moves, and gives the name of the task's running session
// ("" for none):
//   - git can follow the move: each worktree's repo can be found, from
//     where it is, where a migrate cut short moved it, or the records
//     (repoDir);
//   - the move is a rename on one disk;
//   - when its session runs, no agent in it is mid-turn or waiting on
//     you, again now: an earlier task's move took time (readySession).
func ready(ctx context.Context, st *sqlite.Store, s Step) (string, error) {
	for _, m := range s.worktrees {
		if repoDir(ctx, st, m, s) == "" && (worktree.IsLinked(m.Path) || worktree.IsLinked(s.newPath(m))) {
			return "", fmt.Errorf("can't find the %s repo of %s, so git couldn't follow its move; run wisp migrate from inside that repo", m.RepoName, m.Path)
		}
	}
	if err := sameDisk(s.From, s.To); err != nil {
		return "", err
	}
	return readySession(st, s.worktrees[0])
}

// readySession is ready's check of the task first is in, which a resumed
// run and its stop check too: when its session runs, no agent in it is
// mid-turn or waiting on you, and a session of its name with no tag is
// tagged with its id, so the run stops it as the task's (it would be a
// conflict otherwise). It gives the session's name, "" for none.
func readySession(st *sqlite.Store, first *task.Worktree) (string, error) {
	name := runningSession(first)
	if name == "" {
		return "", nil
	}
	if reason := agentSkip(liveAgentStatuses(st)(first)); reason != "" {
		return "", errs.New(errs.Conflict, "%s", reason)
	}
	if err := session.TagIfUntagged(name, first.TaskID.Qid()); err != nil {
		return "", err
	}
	return name, nil
}

// readyRun is the workflow's Ready, as stop's first check: until r's
// records move, the task's running session is ready to stop
// (readySession). A run being undone needs nothing of it. A refusal
// leaves the run as it is.
func readyRun(_ context.Context, st *sqlite.Store, r run.Run) error {
	if r.Undo {
		return nil
	}
	p, err := ProgressOf(r)
	if err != nil || p.Moved {
		return err
	}
	id, err := task.ParseID(string(r.TaskID))
	if err != nil {
		return err
	}
	members, err := task.Members(st, id)
	if err != nil || len(members) == 0 {
		return err
	}
	_, err = readySession(st, members[0])
	return err
}

// undoable reports whether r, a migrate run cut short before its records
// moved, did something a cancel would undo: its stop stopped the session
// (Progress.Stopped), or was cut short or failed partway, or its move
// began.
func undoable(r run.Run) bool {
	if p, err := ProgressOf(r); err != nil || p.Stopped {
		return true // a run it can't read is undone, as before
	}
	for _, a := range r.Activities {
		switch {
		case a.Name == "stop" && (a.State == activity.Started || a.State == activity.Failed):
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

// repoDir is a worktree's main checkout, from where it is or where a run
// cut short moved it, or from the records.
func repoDir(ctx context.Context, st *sqlite.Store, w *task.Worktree, s Step) string {
	for _, p := range []string{w.Path, s.newPath(w)} {
		if worktree.IsLinked(p) {
			if dir := repo.MainCheckout(ctx, p); dir != "" {
				return dir
			}
		}
	}
	return task.MainCheckoutOf(ctx, st, w, ".")
}

// handStarted lists the Claude Codes in procs running in dir or below
// that aren't under the panes of session (whose agents migrate resumes):
// a Claude you started yourself isn't wisp's to resume.
func handStarted(procs []snapshot.Proc, dir, sessionName string) []int {
	panes := map[int]bool{}
	if sessionName != "" {
		out, _ := tmux.ListSessionPanes(sessionName, "#{pane_pid}")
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
