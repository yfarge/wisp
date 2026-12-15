package view

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git/gittest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

var gatherStart = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

// gatherFixture is a store in a temp folder, a tasks folder, and a
// Composer over them whose clock is the fixture's.
type gatherFixture struct {
	st       *sqlite.Store
	tasksDir string
	c        *Composer
	clock    time.Time
}

func newGatherFixture(t *testing.T) *gatherFixture {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g := &gatherFixture{st: st, tasksDir: t.TempDir(), clock: gatherStart}
	g.c = New(st, g.tasksDir)
	g.c.now = func() time.Time { return g.clock }
	return g
}

// add records a worktree of repo in the task called name, in the task's
// folder under the tasks folder, and makes its folder.
func (g *gatherFixture) add(t *testing.T, name, repo string, archived bool) *task.Worktree {
	t.Helper()
	folder := filepath.Join(g.tasksDir, name)
	w := &task.Worktree{Name: name, Repo: "github.com/acme/" + repo, RepoName: repo,
		Path: filepath.Join(folder, repo), CreatedAt: gatherStart.Add(-40 * 24 * time.Hour), Archived: archived}
	if err := os.MkdirAll(w.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	return tasktest.MustAdd(t, g.st, w, folder)
}

func (g *gatherFixture) gather(t *testing.T) Facts {
	t.Helper()
	f, err := g.c.Gather(context.Background())
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	return f
}

// sandboxServer points tmux at a -L server of the test's own. When the
// test ends, it kills that server, if one runs, and then removes the
// socket file tmux leaves behind. A server it can't kill keeps its socket,
// so it can still be reached by its -L name.
func sandboxServer(t *testing.T) {
	t.Helper()
	label := fmt.Sprintf("wisp-view-%d-%s", os.Getpid(), t.Name())
	t.Setenv("WISP_TMUX_SOCKET", label)
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	socket := filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), label)
	t.Cleanup(func() {
		if err := tmux.KillServer(); err != nil && !errors.Is(err, tmux.ErrNoServer) {
			t.Errorf("killing the test's tmux server: %v; its socket %s stays", err, socket)
			return
		}
		if err := os.Remove(socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("removing the test's tmux socket: %v", err)
		}
	})
}

// run records w's task's session, named after the task, and starts it on
// the test's server (sandboxServer's) with one window, which it returns.
func (g *gatherFixture) run(t *testing.T, w *task.Worktree) string {
	t.Helper()
	if _, err := session.Create(g.st.DB, w.TaskID.Qid(), w.TaskName); err != nil {
		t.Fatal(err)
	}
	out, err := tmux.NewSession(tmux.NewSessionOptions{Name: w.TaskName, Window: "shell", Dir: w.Path, Format: "#{window_id}\t#{socket_path}"})
	if err != nil {
		t.Fatalf("new session %s: %v", w.TaskName, err)
	}
	window, socket, _ := strings.Cut(out, "\t")
	if filepath.Base(socket) != os.Getenv("WISP_TMUX_SOCKET") {
		t.Fatalf("the server's socket is %q, want the test's own", socket)
	}
	return window
}

// gitRepo makes w's folder a git repo with one commit, made at at.
func gitRepo(t *testing.T, w *task.Worktree, at time.Time) {
	t.Helper()
	t.Setenv("GIT_COMMITTER_DATE", at.Format(time.RFC3339))
	gittest.Run(t, w.Path, "init", "-q", "-b", "main")
	gittest.Run(t, w.Path, "commit", "-q", "--allow-empty", "-m", "first")
}

// beginSetup starts a setup run for w, which stays unfinished.
func (g *gatherFixture) beginSetup(t *testing.T, w *task.Worktree) runs.ID {
	t.Helper()
	id, err := runs.Begin(g.st, &runs.Target{ID: w.ID, TaskID: w.TaskID.Qid(), Label: w.Qualified(), Path: w.Path})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// finishSetup records run id's success, with w's lockfiles' hashes.
func (g *gatherFixture) finishSetup(t *testing.T, w *task.Worktree, id runs.ID) {
	t.Helper()
	if _, err := runs.Finished(g.st.DB, id, 0, time.Now(), w.Path); err != nil {
		t.Fatal(err)
	}
}

// writeLockfile writes a pnpm lockfile in w with content, modified at at.
func writeLockfile(t *testing.T, w *task.Worktree, content string, at time.Time) {
	t.Helper()
	path := filepath.Join(w.Path, "pnpm-lock.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// startRun records run n of the task w is in, in state, owned by owner,
// with one activity, and returns it.
func (g *gatherFixture) startRun(t *testing.T, n uint64, w *task.Worktree, state run.State, owner run.Owner) run.Run {
	t.Helper()
	id := qidtest.ID[qid.Run](n)
	r := run.Run{
		ID: id, DisplayID: id.DisplayID(), Workflow: "remove", Version: 1,
		TaskID: w.TaskID.Qid(), Task: w.TaskName, Caller: actor.Actor{Kind: actor.User},
		State: state, Owner: owner, StartedAt: gatherStart, UpdatedAt: gatherStart,
		Activities: []activity.Row{{Seq: 1, Name: "trash:" + w.RepoName, Kind: activity.Checked, State: activity.Pending}},
	}
	switch state {
	case run.Parked:
		r.Reason, r.ParkedSeq = "conflict", 1
	case run.Completed, run.Cancelled, run.Failed:
		r.EndedAt = gatherStart
	}
	if err := run.Insert(g.st.DB, r); err != nil {
		t.Fatal(err)
	}
	return r
}

// counter counts calls by key; it's safe from several goroutines.
type counter struct {
	mu sync.Mutex
	n  map[string]int
}

func newCounter() *counter { return &counter{n: map[string]int{}} }

func (c *counter) add(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n[key]++
}

func (c *counter) get(key string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[key]
}

func TestGatherReadsEveryFact(t *testing.T) {
	sandboxServer(t)
	g := newGatherFixture(t)
	live := g.add(t, "live", "backend", false)
	gitRepo(t, live, gatherStart.Add(-48*time.Hour))
	// A stopped task, whose worktree's last commit is read (finding 16).
	stopped := g.add(t, "stopped", "backend", false)
	committed := gatherStart.Add(-24 * time.Hour)
	gitRepo(t, stopped, committed)

	writeLockfile(t, live, "lock v1", gatherStart.Add(-time.Hour))
	g.finishSetup(t, live, g.beginSetup(t, live))
	window := g.run(t, live)

	paneID := qidtest.ID[qid.Pane](1)
	if err := pane.Register(g.st, pane.Pane{ID: paneID, SessionID: live.TaskID.Qid(), TmuxPane: "%0", Window: window}); err != nil {
		t.Fatal(err)
	}
	agentID, err := agent.Start(g.st, paneID, live.TaskID.Qid(), "claude", agent.SourceStartup, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := status.Set(g.st, status.Change{PaneID: paneID, Status: status.Working, Agent: "claude", Source: status.SourceHook}); err != nil {
		t.Fatal(err)
	}
	if err := conversation.New(g.st, paneID, agent.Info{SessionID: "conv-1", Title: "Fixing the build"}); err != nil {
		t.Fatal(err)
	}
	owner := run.Owner{PID: 7, Started: "Fri Dec 11 11:00:00 2026"}
	removing := g.startRun(t, 1, stopped, run.Running, owner)
	g.c.alive = func(pid int, started string) (bool, error) { return pid == 7, nil }

	f := g.gather(t)

	// Every map has an entry, so a fact added to Facts and not gathered
	// fails here.
	v := reflect.ValueOf(f)
	for i := range v.NumField() {
		if v.Field(i).Len() == 0 {
			t.Errorf("Facts.%s is empty", v.Type().Field(i).Name)
		}
	}
	if got := f.Tasks[live.TaskID]; got.Name != "live" {
		t.Errorf("Tasks[live] = %+v", got)
	}
	if got := f.Members[live.TaskID]; len(got) != 1 || got[0] != live.ID {
		t.Errorf("Members[live] = %v, want [%s]", got, live.ID)
	}
	if got := f.Worktrees[live.ID]; got.Path != live.Path {
		t.Errorf("Worktrees[live] = %+v", got)
	}
	if !f.OnDisk[live.ID] {
		t.Error("OnDisk[live] = false, want true: its folder is a git repo")
	}
	if old, ok := f.OldLayout[live.ID]; !ok || old {
		t.Errorf("OldLayout[live] = %v, %v; want false: it's in the tasks folder", old, ok)
	}
	if got := f.Branches[live.ID]; got != "main" {
		t.Errorf("Branches[live] = %q, want main", got)
	}
	if got := f.LastCommit[stopped.ID]; !got.Equal(committed) {
		t.Errorf("LastCommit[stopped] = %v, want %v", got, committed)
	}
	if _, ok := f.LastCommit[live.ID]; ok {
		t.Error("LastCommit has the running task's worktree")
	}
	if got := f.Sessions[live.TaskID]; got.Name != "live" {
		t.Errorf("Sessions[live] = %+v", got)
	}
	if got := f.Running["live"]; len(got) != 1 || got[0].ID != window || got[0].Name != "shell" {
		t.Errorf("Running[live] = %+v, want its window %s", got, window)
	}
	if f.Ports[live.TaskID] == 0 {
		t.Error("Ports[live] = 0, want the number its setup took")
	}
	p := f.Setup[live.ID]
	if p.Latest == nil || !p.Latest.Succeeded() || p.LastSuccess == nil || p.Hashes["pnpm-lock.yaml"] == "" {
		t.Errorf("Setup[live] = %+v, want a run that succeeded and its lockfile's hash", p)
	}
	if got := f.Panes[live.TaskID]; len(got) != 1 || got[0].ID != paneID || got[0].AgentID != agentID {
		t.Errorf("Panes[live] = %+v, want pane %s with agent %s", got, paneID, agentID)
	}
	if got := f.Conversations[agentID]; got.Title != "Fixing the build" {
		t.Errorf("Conversations[%s] = %+v", agentID, got)
	}
	if got := f.Runs[stopped.TaskID]; got.ID != removing.ID || len(got.Activities) != 1 {
		t.Errorf("Runs[stopped] = %+v, want run %s with its activity", got, removing.ID)
	}
	if !f.RunOwners[removing.ID] {
		t.Errorf("RunOwners[%s] = false, want its owner live", removing.ID)
	}
}

// Gather reads the unfinished runs, by task, with their activities, and
// asks once whether each distinct owner still runs: a run with no owner
// asks nothing, and an owner that can't be checked counts as live, as the
// engine counts it. With no runs it asks nothing.
func TestGatherReadsRunsAndTheirOwners(t *testing.T) {
	g := newGatherFixture(t)
	calls := newCounter()
	g.c.alive = func(pid int, started string) (bool, error) {
		calls.add(fmt.Sprintf("%d %s", pid, started))
		switch pid {
		case 1:
			return true, nil
		case 3:
			return false, errors.New("ps failed")
		}
		return false, nil
	}
	a := g.add(t, "a", "backend", false)
	b := g.add(t, "b", "backend", false)
	c := g.add(t, "c", "backend", false)
	d := g.add(t, "d", "backend", false)
	e := g.add(t, "e", "backend", false)

	f := g.gather(t)
	if len(f.Runs) != 0 || len(f.RunOwners) != 0 || len(calls.n) != 0 {
		t.Fatalf("with no runs: Runs %v, RunOwners %v, %d Alive calls; want none", f.Runs, f.RunOwners, len(calls.n))
	}

	live, dead, unsure := run.Owner{PID: 1, Started: "s1"}, run.Owner{PID: 2, Started: "s2"}, run.Owner{PID: 3, Started: "s3"}
	ra := g.startRun(t, 1, a, run.Running, live)
	rb := g.startRun(t, 2, b, run.Undoing, live) // the same owner as a's
	rc := g.startRun(t, 3, c, run.Running, dead)
	rd := g.startRun(t, 4, d, run.Running, unsure)
	re := g.startRun(t, 5, e, run.Parked, run.Owner{})
	ended := g.startRun(t, 6, e, run.Completed, run.Owner{})

	f = g.gather(t)
	for _, r := range []run.Run{ra, rb, rc, rd, re} {
		if got := f.Runs[task.ID(r.TaskID)]; got.ID != r.ID || len(got.Activities) != 1 {
			t.Errorf("Runs[%s] = %+v, want run %s with its activity", r.Task, got, r.ID)
		}
	}
	if len(f.Runs) != 5 {
		t.Errorf("Runs has %d runs, want 5: the ended run %s isn't unfinished", len(f.Runs), ended.ID)
	}
	want := map[run.ID]bool{ra.ID: true, rb.ID: true, rc.ID: false, rd.ID: true}
	if !reflect.DeepEqual(f.RunOwners, want) {
		t.Errorf("RunOwners = %v, want %v", f.RunOwners, want)
	}
	for _, key := range []string{"1 s1", "2 s2", "3 s3"} {
		if n := calls.get(key); n != 1 {
			t.Errorf("Alive(%s) was called %d times, want once", key, n)
		}
	}
	if len(calls.n) != 3 {
		t.Errorf("Alive was called for %v, want only the three owners", calls.n)
	}
}

func TestGatherReadsCommitsOnlyForTasksNotRunning(t *testing.T) {
	sandboxServer(t)
	g := newGatherFixture(t)
	live := g.add(t, "live", "backend", false)
	g.run(t, live)
	archived := g.add(t, "stopped", "backend", true)
	unarchived := g.add(t, "stopped", "frontend", false)
	calls := newCounter()
	g.c.lastCommit = func(path string) time.Time {
		calls.add(path)
		return gatherStart.Add(-time.Hour)
	}

	f := g.gather(t)

	if n := calls.get(live.Path); n != 0 {
		t.Errorf("the running task's worktree was asked %d times, want none", n)
	}
	for _, w := range []*task.Worktree{archived, unarchived} {
		if n := calls.get(w.Path); n != 1 {
			t.Errorf("%s was asked %d times, want once", w.Qualified(), n)
		}
		if _, ok := f.LastCommit[w.ID]; !ok {
			t.Errorf("LastCommit has no %s", w.Qualified())
		}
	}
}

func TestCommitTimesAreCachedForFiveMinutes(t *testing.T) {
	g := newGatherFixture(t)
	ws := []*task.Worktree{g.add(t, "a", "backend", false), g.add(t, "a", "frontend", false)}
	calls := newCounter()
	g.c.lastCommit = func(path string) time.Time {
		calls.add(path)
		return gatherStart.Add(-time.Hour)
	}
	want := func(when string, n int) {
		t.Helper()
		for _, w := range ws {
			if got := calls.get(w.Path); got != n {
				t.Errorf("%s: %s asked %d times, want %d", when, w.Qualified(), got, n)
			}
		}
	}

	g.gather(t)
	want("first gather", 1)
	g.clock = gatherStart.Add(4*time.Minute + 59*time.Second)
	f := g.gather(t)
	want("4m59s later", 1)
	if got := f.LastCommit[ws[0].ID]; !got.Equal(gatherStart.Add(-time.Hour)) {
		t.Errorf("4m59s later, LastCommit = %v, want the cached time", got)
	}
	g.clock = gatherStart.Add(5*time.Minute + time.Second)
	g.gather(t)
	want("5m01s later", 2)
}

func TestSetupReadsAreCachedForThreeSeconds(t *testing.T) {
	g := newGatherFixture(t)
	w := g.add(t, "a", "backend", false)
	locks, hashes := newCounter(), newCounter()
	g.c.locked = func(id worktree.ID) bool {
		locks.add(string(id))
		return true
	}
	g.c.hashLockfiles = func(dir string) map[string]string {
		hashes.add(dir)
		return runs.LockfileHashes(dir)
	}
	want := func(when string, nLocks, nHashes int) {
		t.Helper()
		if got := locks.get(string(w.ID)); got != nLocks {
			t.Errorf("%s: the lock was read %d times, want %d", when, got, nLocks)
		}
		if got := hashes.get(w.Path); got != nHashes {
			t.Errorf("%s: the lockfiles were hashed %d times, want %d", when, got, nHashes)
		}
	}
	writeLockfile(t, w, "lock v1", gatherStart.Add(-time.Hour))
	g.finishSetup(t, w, g.beginSetup(t, w))
	second := g.beginSetup(t, w)

	f := g.gather(t)
	want("first gather", 1, 1)
	if p := f.Setup[w.ID]; p.Latest == nil || p.Latest.ID != second || !p.Locked || p.Hashes["pnpm-lock.yaml"] == "" {
		t.Fatalf("first gather: Setup = %+v, want run %s, locked, and the lockfile's hash", p, second)
	}
	before := f.Setup[w.ID].Hashes["pnpm-lock.yaml"]

	g.clock = gatherStart.Add(2 * time.Second)
	g.gather(t)
	want("2s later", 1, 1)

	// The runs come fresh: a run that finished shows at once.
	g.finishSetup(t, w, second)
	g.clock = gatherStart.Add(2500 * time.Millisecond)
	f = g.gather(t)
	want("after the run finished", 1, 1)
	if p := f.Setup[w.ID]; p.Latest == nil || p.Latest.ID != second || !p.Latest.Succeeded() {
		t.Errorf("after the run finished: Latest = %+v, want run %s, succeeded", p.Latest, second)
	}

	// A run that started reads the lock fresh (finding 18).
	third := g.beginSetup(t, w)
	g.clock = gatherStart.Add(2700 * time.Millisecond)
	f = g.gather(t)
	want("after a run started", 2, 1)
	if p := f.Setup[w.ID]; p.Latest == nil || p.Latest.ID != third || !p.Locked {
		t.Errorf("after a run started: Setup = %+v, want run %s, locked", p, third)
	}

	// 3 s after the first gather the lockfiles are read again; the third
	// run's lock, read 1.3 s ago, isn't.
	writeLockfile(t, w, "lock v2", gatherStart.Add(time.Second))
	g.clock = gatherStart.Add(4 * time.Second)
	f = g.gather(t)
	want("4s later", 2, 2)
	if got := f.Setup[w.ID].Hashes["pnpm-lock.yaml"]; got == before || got == "" {
		t.Errorf("4s later, the lockfile's hash = %q, want a new one", got)
	}

	g.clock = gatherStart.Add(6 * time.Second)
	g.gather(t)
	want("6s later", 3, 2)
}

// Hashing is what costs (finding 19): a lockfile whose size and modified
// time haven't changed isn't read again.
func TestLockfilesAreHashedOnlyWhenTheyChange(t *testing.T) {
	g := newGatherFixture(t)
	w := g.add(t, "a", "backend", false)
	writeLockfile(t, w, "lock v1", gatherStart.Add(-time.Hour))
	g.finishSetup(t, w, g.beginSetup(t, w))
	hashes := newCounter()
	g.c.hashLockfiles = func(dir string) map[string]string {
		hashes.add(dir)
		return runs.LockfileHashes(dir)
	}

	first := g.gather(t).Setup[w.ID].Hashes
	g.clock = gatherStart.Add(10 * time.Second)
	again := g.gather(t).Setup[w.ID].Hashes
	if n := hashes.get(w.Path); n != 1 || !reflect.DeepEqual(again, first) {
		t.Errorf("unchanged: hashed %d times, hashes %v; want once, still %v", n, again, first)
	}

	writeLockfile(t, w, "lock v2 is longer", gatherStart.Add(time.Minute))
	g.clock = gatherStart.Add(20 * time.Second)
	changed := g.gather(t).Setup[w.ID].Hashes
	if n := hashes.get(w.Path); n != 2 || reflect.DeepEqual(changed, first) {
		t.Errorf("changed: hashed %d times, hashes %v; want twice, new hashes", n, changed)
	}

	if err := os.Remove(filepath.Join(w.Path, "pnpm-lock.yaml")); err != nil {
		t.Fatal(err)
	}
	g.clock = gatherStart.Add(30 * time.Second)
	removed := g.gather(t).Setup[w.ID].Hashes
	if n := hashes.get(w.Path); n != 3 || len(removed) != 0 {
		t.Errorf("removed: hashed %d times, hashes %v; want three times, none", n, removed)
	}
}

func TestGatherWithNoTmuxServerShowsNothingRunning(t *testing.T) {
	t.Setenv("WISP_TMUX_SOCKET", filepath.Join(t.TempDir(), "tmux"))
	g := newGatherFixture(t)
	w := g.add(t, "a", "backend", false)
	if _, err := session.Create(g.st.DB, w.TaskID.Qid(), w.TaskName); err != nil {
		t.Fatal(err)
	}
	paneID := qidtest.ID[qid.Pane](1)
	if err := pane.Register(g.st, pane.Pane{ID: paneID, SessionID: w.TaskID.Qid(), TmuxPane: "%0", Window: "@0"}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(g.st, paneID, w.TaskID.Qid(), "claude", agent.SourceStartup, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := status.Set(g.st, status.Change{PaneID: paneID, Status: status.Working, Agent: "claude", Source: status.SourceHook}); err != nil {
		t.Fatal(err)
	}

	var reported []error
	g.c.Report = func(err error) { reported = append(reported, err) }

	f, err := g.c.Gather(context.Background())
	if err != nil {
		t.Fatalf("Gather: %v, want no error", err)
	}
	if f.Running == nil || len(f.Running) != 0 {
		t.Errorf("Running = %#v, want an empty map", f.Running)
	}
	// No server isn't an error: nothing runs.
	if len(reported) != 0 {
		t.Errorf("Gather reported %v, want nothing", reported)
	}
	items := Assemble(f, gatherStart)
	if len(items) != 1 {
		t.Fatalf("Assemble gave %d items, want 1", len(items))
	}
	for _, it := range items {
		if it.Live || len(it.Agents) != 0 || it.Attention != "" {
			t.Errorf("%s: Live %v, %d agents, attention %q; want not running, none, none", it.Name, it.Live, len(it.Agents), it.Attention)
		}
	}
}

// tmux failing reads as nothing running, and Gather tells Report why.
// With no tmux to run, it fails.
func TestGatherReportsATmuxError(t *testing.T) {
	g := newGatherFixture(t)
	t.Setenv("PATH", t.TempDir())
	var reported []error
	g.c.Report = func(err error) { reported = append(reported, err) }

	f := g.gather(t)

	if f.Running == nil || len(f.Running) != 0 {
		t.Errorf("Running = %#v, want an empty map", f.Running)
	}
	if len(reported) != 1 || !strings.HasPrefix(reported[0].Error(), "tmux list-windows: ") {
		t.Errorf("Gather reported %v, want tmux's one error", reported)
	}

	// With no Report, the error is dropped.
	g.c.Report = nil
	g.gather(t)
}

// Any database error fails Gather, with zero Facts: one before the reads
// begin, and one part-way, after the tasks were read. The error names the
// read that failed.
func TestGatherFailsWhenTheDatabaseFails(t *testing.T) {
	cases := map[string]struct {
		breakDB func(t *testing.T, st *sqlite.Store)
		prefix  string
	}{
		"a closed store": {func(t *testing.T, st *sqlite.Store) {
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
		}, ""},
		// Gather reads conversations last.
		"the conversation table dropped": {func(t *testing.T, st *sqlite.Store) {
			if _, err := st.DB.Exec("DROP TABLE conversation"); err != nil {
				t.Fatal(err)
			}
		}, "reading conversations: "},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			g := newGatherFixture(t)
			g.add(t, "a", "backend", false)
			c.breakDB(t, g.st)

			f, err := g.c.Gather(context.Background())
			if err == nil || !strings.HasPrefix(err.Error(), c.prefix) {
				t.Errorf("Gather = %v, want an error starting %q", err, c.prefix)
			}
			if !reflect.DeepEqual(f, Facts{}) {
				t.Errorf("Gather gave %+v, want zero Facts", f)
			}
		})
	}
}

// An empty database gathers nothing, with no error, and assembles no
// Items.
func TestGatherOnAnEmptyDatabase(t *testing.T) {
	g := newGatherFixture(t)

	f := g.gather(t)

	v := reflect.ValueOf(f)
	for i := range v.NumField() {
		if n := v.Field(i).Len(); n != 0 {
			t.Errorf("Facts.%s has %d entries, want none", v.Type().Field(i).Name, n)
		}
	}
	if items := Assemble(f, gatherStart); items == nil || len(items) != 0 {
		t.Errorf("Assemble = %#v, want no Items", items)
	}
}

// Gather reads in a read-only transaction, which SQLite begins deferred,
// so it doesn't wait behind a writer (finding 17).
func TestGatherDoesNotWaitForAWriter(t *testing.T) {
	g := newGatherFixture(t)
	g.add(t, "a", "backend", false)
	// The store begins every other transaction immediate: this one holds
	// the write lock until the test ends.
	tx, err := g.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	f, err := g.c.Gather(ctx)
	if err != nil || len(f.Tasks) != 1 {
		t.Fatalf("Gather beside a writer = %d tasks, %v; want the task, no error", len(f.Tasks), err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("Gather took %v beside a writer, want no wait", d)
	}
}

func TestGatherRunsGitAtMostEightAtOnce(t *testing.T) {
	g := newGatherFixture(t)
	for i := range 20 {
		g.add(t, "a", fmt.Sprintf("repo%02d", i), false)
	}
	var (
		mu             sync.Mutex
		inFlight, most int
		eight          = make(chan struct{})
		closed         bool
	)
	g.c.lastCommit = func(string) time.Time {
		mu.Lock()
		inFlight++
		most = max(most, inFlight)
		if inFlight == 8 && !closed {
			close(eight)
			closed = true
		}
		mu.Unlock()
		// Wait until 8 run together, or give up: a Gather that runs git
		// one at a time never gets there.
		select {
		case <-eight:
		case <-time.After(2 * time.Second):
		}
		// Hold on a moment, so a Gather with no limit piles up more.
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		return gatherStart
	}

	f := g.gather(t)

	if most != 8 {
		t.Errorf("at most %d ran at once, want exactly 8", most)
	}
	if len(f.LastCommit) != 20 {
		t.Errorf("LastCommit has %d worktrees, want 20", len(f.LastCommit))
	}
}

// A Following composer reads its tasks folder at each Gather: wispd's
// follows config.toml (7b-5 F12), so a worktree's layout is read against
// the tasks folder in force.
func TestAFollowingComposerReadsItsTasksFolderAtEachGather(t *testing.T) {
	sandboxServer(t)
	g := newGatherFixture(t)
	w := g.add(t, "feat", "backend", false)
	dir := g.tasksDir
	g.c = Following(g.st, func() string { return dir })
	g.c.now = func() time.Time { return g.clock }
	if g.gather(t).OldLayout[w.ID] {
		t.Error("a worktree in the tasks folder reads as the old layout")
	}
	dir = t.TempDir()
	if !g.gather(t).OldLayout[w.ID] {
		t.Error("once the tasks folder moved, the worktree still reads as in it")
	}
}

// Gather's tmux read takes its context: a hung tmux is killed once the
// context ends, so the task watch's read returns, and the tmux doesn't
// outlive wispd. The killed tmux isn't reported as tmux failing.
func TestGatherKillsAHungTmuxWhenItsContextEnds(t *testing.T) {
	g := newGatherFixture(t)
	g.add(t, "a", "backend", false)
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	script := "#!/bin/sh\ntouch '" + started + "'\nexec sleep 5\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	var reported []error // read once Gather has returned
	g.c.Report = func(err error) { reported = append(reported, err) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := g.c.Gather(ctx); done <- err }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Gather didn't run tmux")
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Gather = %v, want its context's error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Gather didn't return once its context ended")
	}
	// A request that went away, or wispd stopping, isn't tmux failing.
	if len(reported) != 0 {
		t.Errorf("Gather reported %v, want nothing for a tmux its context killed", reported)
	}
}

// The picker's setup badges come from RepoRow.Setup, which Gather and
// Assemble make from the run, its window and the setup lock: failed only
// when the run failed or died.
func TestThePickerSaysSetupFailedOnlyWhenItFailedOrDied(t *testing.T) {
	sandboxServer(t)
	g := newGatherFixture(t)
	w := g.add(t, "feat", "backend", false)
	g.run(t, w)
	// A Composer of its own each time: one keeps the setup lock it read
	// for 3 seconds.
	state := func() SetupRow {
		t.Helper()
		f, err := New(g.st, g.tasksDir).Gather(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range Assemble(f, g.clock) {
			if it.Name == "feat" {
				return it.Repos[0].Setup
			}
		}
		t.Fatal("no task feat")
		return SetupRow{}
	}

	id := g.beginSetup(t, w)
	window, err := tmux.NewWindow(w.TaskName, runs.WindowName(w.RepoName, w.InTask), w.Path, "#{window_id}")
	if err != nil {
		t.Fatal(err)
	}
	if got := state(); got.State != "running" || !got.Running || got.Failed {
		t.Errorf("a setup still running in its window: %+v, want running", got)
	}
	if err := tmux.KillWindow(window); err != nil {
		t.Fatal(err)
	}
	if got := state(); got.State != "died" || !got.Failed {
		t.Errorf("a setup whose window went without finishing: %+v, want died, counted as failed", got)
	}
	// wisp setup on a worktree with no session runs in a terminal, with
	// no window, holding the setup lock.
	release, err := runs.Lock(g.st, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := state(); got.State != "running" || !got.Running || got.Failed {
		t.Errorf("a setup running in a terminal: %+v, want running", got)
	}
	release()
	if _, err := runs.Finished(g.st.DB, id, 3, time.Now(), w.Path); err != nil {
		t.Fatal(err)
	}
	if got := state(); got.State != "failed" || !got.Failed || !got.Rerun {
		t.Errorf("a setup that exited 3: %+v, want failed, to rerun", got)
	}
}
