package runs

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
)

type fixture struct {
	st  *sqlite.Store
	ws  *Target
	out *bytes.Buffer
}

// fixtureN numbers the ids addWorktree makes, so each target's are its own.
var fixtureN atomic.Uint64

// addWorktree inserts a task and a worktree as rows, and returns the target
// naming both. Nothing here reads task_member, so there is no member row.
func addWorktree(t *testing.T, st *sqlite.Store, name, path string) *Target {
	t.Helper()
	n := fixtureN.Add(1)
	taskID, id := qidtest.ID[qid.Task](n), qidtest.ID[qid.Worktree](n)
	label := "backend/" + name
	if _, err := st.DB.Exec("INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, ?, ?, ?)",
		taskID, taskID.DisplayID(), label, path, sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO worktree (id, display_id, repo, repo_name, name, path, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, id, id.DisplayID(), "github.com/acme/backend", "backend", name, path, sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	return &Target{ID: id, TaskID: qid.Qid(taskID), Label: label, Path: path}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	st, err := sqlite.Open(filepath.Join(dir, "state", "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	wt := filepath.Join(dir, "backend", "feat")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	return &fixture{st: st, ws: addWorktree(t, st, "feat", wt), out: &bytes.Buffer{}}
}

func (f *fixture) run(t *testing.T, exec string, cmds ...string) *Run {
	t.Helper()
	return runOf(t, f.st, f.ws, scripts.Env{WorktreePath: f.ws.Path, Exec: exec}, f.out, cmds...)
}

// runOf runs cmds as a setup run of w, as wispd and the setup window
// share it: Begin, Started, RunScript, Finished, then Prune. It returns
// the run.
func runOf(t *testing.T, st *sqlite.Store, w *Target, env scripts.Env, out io.Writer, cmds ...string) *Run {
	t.Helper()
	id, err := Begin(st, w)
	if err != nil {
		t.Fatal(err)
	}
	if err := Started(st.DB, id, "", cmds); err != nil {
		t.Fatal(err)
	}
	r, err := Get(st, id)
	if err != nil {
		t.Fatal(err)
	}
	code, err := RunScript(context.Background(), cmds, env, r.LogPath, out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Finished(st.DB, id, code, time.Now(), w.Path); err != nil {
		t.Fatal(err)
	}
	if err := Prune(st, w.ID); err != nil {
		t.Fatal(err)
	}
	if r, err = Get(st, id); err != nil {
		t.Fatal(err)
	}
	return r
}

func (f *fixture) write(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.ws.Path, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestASuccessfulRunRecordsItsLockfileHashes(t *testing.T) {
	f := newFixture(t)
	f.write(t, "pnpm-lock.yaml", "lock v1")

	r := f.run(t, "", "echo hello from setup")

	if !r.Succeeded() {
		t.Fatalf("run = %+v, want success", r)
	}
	if r.LockfileHashes["pnpm-lock.yaml"] == "" {
		t.Errorf("hashes = %v, want pnpm-lock.yaml", r.LockfileHashes)
	}
	log, err := os.ReadFile(r.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"echo hello from setup", "hello from setup"} {
		if !strings.Contains(string(log), want) || !strings.Contains(f.out.String(), want) {
			t.Errorf("log or terminal lacks %q", want)
		}
	}
	if got, _ := Latest(f.st, f.ws.ID); got == nil || got.ID != r.ID {
		t.Errorf("Latest = %+v, want run %s", got, r.ID)
	}
}

func TestRunScriptStopsAtTheFirstFailure(t *testing.T) {
	f := newFixture(t)
	r := f.run(t, "", "exit 3", "echo never")

	if r.Succeeded() || r.ExitCode == nil || *r.ExitCode != 3 {
		t.Fatalf("run = %+v, want exit code 3", r)
	}
	if strings.Contains(f.out.String(), "never") {
		t.Error("ran the command after the failure")
	}
	if len(r.LockfileHashes) != 0 {
		t.Error("a failed run recorded lockfile hashes")
	}
	var hashes sql.NullString
	if err := f.st.DB.QueryRow(`SELECT lockfile_hashes FROM setup_run WHERE id = ?`, r.ID).Scan(&hashes); err != nil {
		t.Fatal(err)
	}
	if hashes.Valid {
		t.Errorf("a failed run stored lockfile_hashes %q, want NULL", hashes.String)
	}
}

func TestRunScriptRunsBehindTheExecPrefix(t *testing.T) {
	f := newFixture(t)
	r := f.run(t, "env SETUP_WRAPPED=1", `test "$SETUP_WRAPPED" = 1`)
	if !r.Succeeded() {
		t.Error("the command didn't see the exec prefix's environment")
	}
}

// stale reads the worktree's last success and its lockfiles now, as the
// composer does, and asks StaleFrom.
func (f *fixture) stale(t *testing.T) bool {
	t.Helper()
	success, err := LatestSuccessFor(f.st.DB, []worktree.ID{f.ws.ID})
	if err != nil {
		t.Fatal(err)
	}
	var last *Run
	if r, ok := success[f.ws.ID]; ok {
		last = &r
	}
	return StaleFrom(last, LockfileHashes(f.ws.Path))
}

func TestStaleWhenALockfileChangesAfterSuccess(t *testing.T) {
	f := newFixture(t)
	f.write(t, "pnpm-lock.yaml", "lock v1")
	f.run(t, "", "true")

	if f.stale(t) {
		t.Error("stale right after a successful run")
	}
	f.write(t, "pnpm-lock.yaml", "lock v2")
	if !f.stale(t) {
		t.Error("not stale after pnpm-lock.yaml changed")
	}
}

func TestNotStaleWithoutASuccessfulRun(t *testing.T) {
	f := newFixture(t)
	f.write(t, "uv.lock", "x")
	if f.stale(t) {
		t.Error("stale with no runs at all")
	}
}

func TestNeedsRerunOnlyAfterAFailedOrUnfinishedRun(t *testing.T) {
	f := newFixture(t)
	if NeedsRerun(f.st, f.ws.ID) {
		t.Error("needs rerun with no runs (imported worktrees were set up by the old hooks)")
	}
	f.run(t, "", "false")
	if !NeedsRerun(f.st, f.ws.ID) {
		t.Error("no rerun after a failed run")
	}
	f.run(t, "", "true")
	if NeedsRerun(f.st, f.ws.ID) {
		t.Error("rerun after a successful run")
	}
	if _, err := Begin(f.st, f.ws); err != nil { // started, never finished
		t.Fatal(err)
	}
	if !NeedsRerun(f.st, f.ws.ID) {
		t.Error("no rerun after an unfinished run")
	}
}

func TestStateTellsARunInProgressFromOneThatDied(t *testing.T) {
	f := newFixture(t)
	noWindow := func() bool { return false }
	state := func(windowOpen func() bool) State {
		s, _ := StateOf(f.st, f.ws.ID, windowOpen)
		return s
	}
	if s := state(noWindow); s != NotRun {
		t.Errorf("with no runs: %v, want NotRun", s)
	}
	f.run(t, "", "false")
	if s := state(noWindow); s != Failed {
		t.Errorf("after a failed run: %v, want Failed", s)
	}
	f.run(t, "", "true")
	if s := state(noWindow); s != Succeeded {
		t.Errorf("after a successful run: %v, want Succeeded", s)
	}

	if _, err := Begin(f.st, f.ws); err != nil { // started, not finished
		t.Fatal(err)
	}
	if s := state(func() bool { return true }); s != Running {
		t.Errorf("unfinished with its setup window open: %v, want Running", s)
	}
	if s := state(noWindow); s != Died {
		t.Errorf("unfinished with nothing running it: %v, want Died", s)
	}
	// wisp setup on a worktree with no session runs it right there, with
	// no window: the lock it holds says it's still going.
	release, err := Lock(f.st, f.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s := state(noWindow); s != Running {
		t.Errorf("unfinished while wisp setup holds the lock: %v, want Running", s)
	}
	if NeedsRerun(f.st, f.ws.ID) {
		t.Error("a run in progress needs rerunning")
	}
	if _, err := Lock(f.st, f.ws.ID); !errors.Is(err, ErrRunning) {
		t.Errorf("a second Lock: %v, want ErrRunning", err)
	}
	release()
	if s := state(noWindow); s != Died {
		t.Errorf("unfinished once the lock is released: %v, want Died", s)
	}
}

// The lock is named by the worktree's display id, which a build from
// before qids named it by too: a setup it started still holds it.
func TestTheSetupLockIsNamedByTheDisplayID(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(LogDir(f.st), 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := os.OpenFile(filepath.Join(LogDir(f.st), "setup-"+f.ws.ID.DisplayID()+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := syscall.Flock(int(old.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(f.st, f.ws.ID); !errors.Is(err, ErrRunning) {
		t.Errorf("Lock while the display id's lock is held: %v, want ErrRunning", err)
	}
}

// An id that isn't a qid has no display id: its lock is named by the id
// itself, so two such worktrees never share one lock.
func TestTheSetupLockOfAnIDThatIsntAQid(t *testing.T) {
	f := newFixture(t)
	release, err := Lock(f.st, "w1")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := os.Stat(filepath.Join(LogDir(f.st), "setup-w1.lock")); err != nil {
		t.Errorf("w1's lock: %v, want setup-w1.lock", err)
	}
	other, err := Lock(f.st, "w2")
	if err != nil {
		t.Fatalf("Lock(w2) while w1's is held: %v, want its own lock", err)
	}
	other()
}

func TestKeepsTheLastTwentyRunsAndTheirLogs(t *testing.T) {
	f := newFixture(t)
	var first *Run
	for i := 0; i < 22; i++ {
		r := f.run(t, "", "true")
		if i == 0 {
			first = r
		}
	}
	var n int
	if err := f.st.DB.QueryRow("SELECT COUNT(*) FROM setup_run WHERE worktree_id = ?", f.ws.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 20 {
		t.Errorf("runs kept = %d, want 20", n)
	}
	if _, err := os.Stat(first.LogPath); !os.IsNotExist(err) {
		t.Errorf("the oldest run's log is still there: %v", err)
	}
}

func TestRemoveLogsDeletesEveryRunsLog(t *testing.T) {
	f := newFixture(t)
	a := f.run(t, "", "true")
	b := f.run(t, "", "false")

	if err := RemoveLogs(f.st, f.ws.ID); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*Run{a, b} {
		if _, err := os.Stat(r.LogPath); !os.IsNotExist(err) {
			t.Errorf("log %s still there", r.LogPath)
		}
	}
}

func TestFirstSetupTakesTheLowestFreeNumber(t *testing.T) {
	f := newFixture(t)
	add := func(name string) *Target { return addWorktree(t, f.st, name, t.TempDir()) }
	number := func(w *Target) int {
		var n int
		if err := f.st.DB.QueryRow(`SELECT COALESCE((SELECT number FROM port_block WHERE task_id = ?), 0)`, w.TaskID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := number(f.ws); n != 0 {
		t.Fatalf("before setup: number %d, want none", n)
	}
	if _, err := Begin(f.st, f.ws); err != nil {
		t.Fatal(err)
	}
	if _, err := Begin(f.st, f.ws); err != nil {
		t.Fatal(err)
	}
	second := add("second")
	if _, err := Begin(f.st, second); err != nil {
		t.Fatal(err)
	}
	if number(f.ws) != 1 || number(second) != 2 || f.ws.Number != 1 {
		t.Fatalf("numbers = %d, %d, want 1 and 2 kept across reruns", number(f.ws), number(second))
	}
	// What wisp remove does to the first worktree's rows.
	if _, err := f.st.DB.Exec(`DELETE FROM setup_run WHERE worktree_id = ?`, f.ws.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB.Exec(`DELETE FROM worktree WHERE id = ?`, f.ws.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB.Exec(`DELETE FROM task WHERE id = ?`, f.ws.TaskID); err != nil {
		t.Fatal(err)
	}
	if err := ports.Free(f.st.DB, f.ws.TaskID); err != nil {
		t.Fatal(err)
	}
	third := add("third")
	if _, err := Begin(f.st, third); err != nil {
		t.Fatal(err)
	}
	if n := number(third); n != 1 {
		t.Errorf("after remove: the next worktree got %d, want the freed 1", n)
	}
}

// A setup window records its pane on each run it starts; another run keeps
// its own.
func TestStartedRecordsTheWindowARunsIn(t *testing.T) {
	f := newFixture(t)
	first, err := Begin(f.st, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := Begin(f.st, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	paneID := qidtest.ID[qid.Pane](1)
	if err := Started(f.st.DB, retry, paneID, []string{"true"}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[ID]string{first: "", retry: string(paneID)} {
		var pane string
		if err := f.st.DB.QueryRow(`SELECT COALESCE(pane_id, '') FROM setup_run WHERE id = ?`, id).Scan(&pane); err != nil || pane != want {
			t.Errorf("run %s's pane = %q, %v; want %q", id, pane, err, want)
		}
	}
}

// countRuns counts a worktree's runs.
func countRuns(t *testing.T, st *sqlite.Store, worktreeID worktree.ID) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM setup_run WHERE worktree_id = ?`, worktreeID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDeleteRunsForDeletesOnlyThatWorktreesRuns(t *testing.T) {
	f := newFixture(t)
	w1 := f.ws
	w2 := addWorktree(t, f.st, "other", t.TempDir())
	var w1Run ID
	for _, w := range []*Target{w1, w1, w2, w2} {
		id, err := Begin(f.st, w)
		if err != nil {
			t.Fatal(err)
		}
		if w == w1 {
			w1Run = id
		}
	}
	if _, err := f.st.DB.Exec(`INSERT INTO status (setup_run_id, status, since) VALUES (?, 'working', ?)`, w1Run, sqlite.Now()); err != nil {
		t.Fatal(err)
	}

	tx, err := f.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := DeleteRunsFor(asUser, tx, TeardownTarget{Worktree: worktree.Worktree{ID: w1.ID}, TaskID: w1.TaskID}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	if n := countRuns(t, f.st, w1.ID); n != 0 {
		t.Errorf("w1 has %d runs, want 0", n)
	}
	var statuses int
	if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM status WHERE setup_run_id = ?`, w1Run).Scan(&statuses); err != nil || statuses != 0 {
		t.Errorf("w1's status rows = %d, %v; want 0", statuses, err)
	}
	if n := countRuns(t, f.st, w2.ID); n != 2 {
		t.Errorf("w2 has %d runs, want 2", n)
	}
}

// A run is recorded in a pane by Started. The newest is the one with the
// highest seq, the same run domain-status shows for the pane, even when a
// lower seq started later.
func TestLatestRunOfAPane(t *testing.T) {
	f := newFixture(t)
	inPane := qidtest.ID[qid.Pane](1)
	elsewhere := qidtest.ID[qid.Pane](2)
	seq := 0
	add := func(w *Target, started time.Time, p pane.ID) ID {
		t.Helper()
		seq++
		id := qid.NewOf[qid.SetupRun](started)
		if _, err := f.st.DB.Exec(`INSERT INTO setup_run (id, display_id, seq, worktree_id, started_at, log_path, pane_id)
			VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, ''))`, id, id.DisplayID(), seq, w.ID, sqlite.Stamp(started), "/log", string(p)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	t0 := time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC)
	add(f.ws, t0.Add(time.Hour), inPane) // lower seq than the next, but started later
	highest := add(f.ws, t0, inPane)
	add(f.ws, t0.Add(2*time.Hour), elsewhere)
	add(f.ws, t0.Add(3*time.Hour), "") // no pane

	got, err := LatestInPane(f.st, inPane)
	if err != nil || got == nil || got.ID != highest {
		t.Fatalf("LatestInPane = %+v, %v; want run %s, the highest seq", got, err, highest)
	}
	if got.PaneID != inPane || got.WorktreeID != f.ws.ID {
		t.Errorf("LatestInPane read pane %q, worktree %q; want %q, %q", got.PaneID, got.WorktreeID, inPane, f.ws.ID)
	}

	if got, err := LatestInPane(f.st, qidtest.ID[qid.Pane](99)); err != nil || got != nil {
		t.Errorf("LatestInPane of a pane with no run = %+v, %v; want nil", got, err)
	}
}

func TestErrRunningIsAConflict(t *testing.T) {
	f := newFixture(t)
	release, err := Lock(f.st, f.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = Lock(f.st, f.ws.ID)
	if !errors.Is(err, ErrRunning) {
		t.Fatalf("a second Lock: %v, want ErrRunning", err)
	}
	if got := errs.CodeOf(err); got != errs.Conflict {
		t.Errorf("CodeOf = %q, want conflict", got)
	}
}

// runOn runs cmd as a setup run of w and returns it.
func runOn(t *testing.T, st *sqlite.Store, w *Target, cmd string) *Run {
	t.Helper()
	return runOf(t, st, w, scripts.Env{WorktreePath: w.Path}, &bytes.Buffer{}, cmd)
}

func TestLatestForKeepsEachWorktreesNewestRun(t *testing.T) {
	f := newFixture(t)
	a := f.ws
	b := addWorktree(t, f.st, "b", t.TempDir())
	c := addWorktree(t, f.st, "c", t.TempDir())
	notAsked := addWorktree(t, f.st, "d", t.TempDir())

	runOn(t, f.st, a, "true")
	aSuccess := runOn(t, f.st, a, "true")
	aLatest := runOn(t, f.st, a, "false")
	bOnly := runOn(t, f.st, b, "true")
	runOn(t, f.st, notAsked, "true")
	ids := []worktree.ID{a.ID, b.ID, c.ID}

	latest, err := LatestFor(f.st.DB, ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(latest) != 2 || latest[a.ID].ID != aLatest.ID || latest[b.ID].ID != bOnly.ID {
		t.Errorf("LatestFor = %+v, want a: run %s and b: run %s only", latest, aLatest.ID, bOnly.ID)
	}
	if r := latest[a.ID]; r.ExitCode == nil || *r.ExitCode != 1 || r.WorktreeID != a.ID {
		t.Errorf("a's latest = %+v, want its failed run read whole", r)
	}

	success, err := LatestSuccessFor(f.st.DB, ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(success) != 2 || success[a.ID].ID != aSuccess.ID || success[b.ID].ID != bOnly.ID {
		t.Errorf("LatestSuccessFor = %+v, want a: run %s and b: run %s only", success, aSuccess.ID, bOnly.ID)
	}
}

// With no ids, sqlc's query asks for IN (NULL), which matches no run.
func TestLatestForWithNoIdsIsEmpty(t *testing.T) {
	f := newFixture(t)
	runOn(t, f.st, f.ws, "true")
	for name, read := range map[string]func(sqlite.Tx, []worktree.ID) (map[worktree.ID]Run, error){
		"LatestFor": LatestFor, "LatestSuccessFor": LatestSuccessFor,
	} {
		got, err := read(f.st.DB, nil)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("%s(nil) = %+v, %v; want an empty map and no error", name, got, err)
		}
	}
}

func TestStateFrom(t *testing.T) {
	at := time.Now()
	exit := func(code int) *Run { return &Run{FinishedAt: &at, ExitCode: &code} }
	unfinished := &Run{}
	type flags struct{ locked, windowOpen bool }
	allFlags := []flags{{false, false}, {true, false}, {false, true}, {true, true}}
	cases := []struct {
		name   string
		latest *Run
		flags  []flags
		want   State
	}{
		{"no run", nil, allFlags, NotRun},
		{"finished, exit 0", exit(0), allFlags, Succeeded},
		{"finished, exit 2", exit(2), allFlags, Failed},
		{"unfinished, locked", unfinished, []flags{{true, false}}, Running},
		{"unfinished, window open", unfinished, []flags{{false, true}}, Running},
		{"unfinished, nothing running it", unfinished, []flags{{false, false}}, Died},
	}
	for _, c := range cases {
		for _, fl := range c.flags {
			if got := StateFrom(c.latest, fl.locked, fl.windowOpen); got != c.want {
				t.Errorf("%s, locked %v, window open %v: %v, want %v", c.name, fl.locked, fl.windowOpen, got, c.want)
			}
		}
	}
}

func TestStaleFrom(t *testing.T) {
	success := &Run{LockfileHashes: map[string]string{"pnpm-lock.yaml": "a", "uv.lock": "b"}}
	cases := []struct {
		name        string
		lastSuccess *Run
		now         map[string]string
		want        bool
	}{
		{"no success", nil, map[string]string{"pnpm-lock.yaml": "x"}, false},
		{"same hashes", success, map[string]string{"pnpm-lock.yaml": "a", "uv.lock": "b"}, false},
		{"a changed hash", success, map[string]string{"pnpm-lock.yaml": "a", "uv.lock": "c"}, true},
		{"an extra file", &Run{LockfileHashes: map[string]string{"pnpm-lock.yaml": "a"}}, map[string]string{"pnpm-lock.yaml": "a", "uv.lock": "b"}, true},
		{"a missing one", success, map[string]string{"pnpm-lock.yaml": "a"}, true},
	}
	for _, c := range cases {
		if got := StaleFrom(c.lastSuccess, c.now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestWantsRerun(t *testing.T) {
	cases := []struct {
		state State
		stale bool
		want  bool
	}{
		{Failed, false, true},
		{Died, false, true},
		{Succeeded, true, true},
		{Running, true, false},
		{Succeeded, false, false},
		{NotRun, false, false},
	}
	for _, c := range cases {
		if got := WantsRerun(c.state, c.stale); got != c.want {
			t.Errorf("WantsRerun(%v, stale %v) = %v, want %v", c.state, c.stale, got, c.want)
		}
	}
}

func TestFailedCoversDied(t *testing.T) {
	for s, want := range map[State]bool{NotRun: false, Succeeded: false, Running: false, Failed: true, Died: true} {
		if got := s.Failed(); got != want {
			t.Errorf("%v.Failed() = %v, want %v", s, got, want)
		}
	}
}

func TestWindowName(t *testing.T) {
	if got := WindowName("backend", true); got != "backend:setup" {
		t.Errorf("in a task: %q, want backend:setup", got)
	}
	if got := WindowName("backend", false); got != "setup" {
		t.Errorf("old layout: %q, want setup", got)
	}
}

// A run's id is a setup run's qid, and its display id, the 8 characters
// wisp prints, is in display_id beside it; ByDisplayID finds the run by it.
func TestASetupRunsDisplayIDIsShort(t *testing.T) {
	f := newFixture(t)
	id, err := Begin(f.st, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := qid.ParseOf[qid.SetupRun](string(id)); err != nil {
		t.Fatalf("Begin gave %q: %v", id, err)
	}
	if len(id.DisplayID()) != 8 {
		t.Errorf("display id %q, want 8 characters", id.DisplayID())
	}
	var display string
	if err := f.st.DB.QueryRow(`SELECT display_id FROM setup_run WHERE id = ?`, id).Scan(&display); err != nil || display != id.DisplayID() {
		t.Errorf("display_id = %q, %v; want %q", display, err, id.DisplayID())
	}
	if got, err := ByDisplayID(f.st.DB, id.DisplayID()); err != nil || got != id {
		t.Errorf("ByDisplayID = %q, %v; want %s", got, err, id)
	}
	if got, err := ByDisplayID(f.st.DB, "zzzzzzzz"); err != nil || got != "" {
		t.Errorf("ByDisplayID of no run = %q, %v; want none", got, err)
	}
	r, err := Get(f.st, id)
	if err != nil || r.ID != id {
		t.Errorf("Get = %+v, %v; want run %s", r, err, id)
	}
}

// A qid orders runs only by their millisecond. Runs begun in one
// millisecond keep their order by seq: the newest is the last begun, in
// Latest, LatestFor and LatestInPane, and a new run's seq comes after
// every other's.
func TestTheNewestRunIsTheLastBegunInOneMillisecond(t *testing.T) {
	f := newFixture(t)
	p := qidtest.ID[qid.Pane](1)
	at := time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC)
	// The first run's qid sorts after the second's.
	first, second := qid.FromSeq[qid.SetupRun](1<<39, at), qid.FromSeq[qid.SetupRun](7, at)
	for i, id := range []qid.Of[qid.SetupRun]{first, second} {
		if _, err := f.st.DB.Exec(`INSERT INTO setup_run (id, display_id, seq, worktree_id, started_at, log_path, pane_id)
			VALUES (?, ?, ?, ?, ?, '/log', ?)`, id, id.DisplayID(), i+1, f.ws.ID, sqlite.Stamp(at), p); err != nil {
			t.Fatal(err)
		}
	}
	if string(first) < string(second) {
		t.Fatalf("the fixture's first id %s sorts before %s", first, second)
	}
	if r, err := Latest(f.st, f.ws.ID); err != nil || r == nil || r.ID != second {
		t.Errorf("Latest = %+v, %v; want %s", r, err, second)
	}
	if r, err := LatestInPane(f.st, p); err != nil || r == nil || r.ID != second {
		t.Errorf("LatestInPane = %+v, %v; want %s", r, err, second)
	}
	if rs, err := LatestFor(f.st.DB, []worktree.ID{f.ws.ID}); err != nil || rs[f.ws.ID].ID != second {
		t.Errorf("LatestFor = %+v, %v; want %s", rs, err, second)
	}
	next, err := Begin(f.st, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	var seq int
	if err := f.st.DB.QueryRow(`SELECT seq FROM setup_run WHERE id = ?`, next).Scan(&seq); err != nil || seq != 3 {
		t.Errorf("a new run's seq = %d, %v; want 3", seq, err)
	}
	if r, err := Latest(f.st, f.ws.ID); err != nil || r == nil || r.ID != next {
		t.Errorf("Latest after Begin = %+v, %v; want %s", r, err, next)
	}
}

// Started records the commands the run runs, one per line, as its script.
func TestStartedRecordsTheScript(t *testing.T) {
	f := newFixture(t)
	r := f.run(t, "", "true", "echo two")
	var script sql.NullString
	if err := f.st.DB.QueryRow(`SELECT script FROM setup_run WHERE id = ?`, r.ID).Scan(&script); err != nil || script.String != "true\necho two" {
		t.Errorf("script = %q, %v; want the two commands", script.String, err)
	}
}

// failedEvents are the setup.failed events in the log, as their payloads.
func failedEvents(t *testing.T, st *sqlite.Store) []FailedPayload {
	t.Helper()
	rows, err := st.DB.Query(`SELECT payload, partition_key FROM event WHERE type = ? ORDER BY seq`, SetupFailed)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []FailedPayload
	for rows.Next() {
		var payload, key string
		if err := rows.Scan(&payload, &key); err != nil {
			t.Fatal(err)
		}
		var p FailedPayload
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			t.Fatal(err)
		}
		if key != string(p.SetupRun) {
			t.Errorf("a setup.failed event's partition key is %q, want its run %s", key, p.SetupRun)
		}
		out = append(out, p)
	}
	return out
}

// Finished writes a run's end. A run that failed raises setup.failed,
// naming the run, the window it ran in and its exit code; one that
// succeeded raises nothing, and records the lockfiles' hashes. A run
// finished already is left as it is: the setup window posts its end, and
// may spool it as well when wispd was slow to answer.
func TestFinishedRaisesSetupFailedForANonZeroExit(t *testing.T) {
	f := newFixture(t)
	f.write(t, "uv.lock", "v1")
	paneID := qidtest.ID[qid.Pane](3)
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

	failed, err := Begin(f.st, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := Started(f.st.DB, failed, paneID, []string{"exit 3"}); err != nil {
		t.Fatal(err)
	}
	if done, err := Finished(f.st.DB, failed, 3, at, f.ws.Path); err != nil || !done {
		t.Fatalf("Finished = %v, %v; want it recorded", done, err)
	}
	r, err := Get(f.st, failed)
	if err != nil {
		t.Fatal(err)
	}
	if r.ExitCode == nil || *r.ExitCode != 3 || r.FinishedAt == nil || !r.FinishedAt.Equal(at) || len(r.LockfileHashes) != 0 {
		t.Errorf("the failed run = %+v, want exit 3 at %v with no hashes", r, at)
	}
	if got := failedEvents(t, f.st); len(got) != 1 || got[0] != (FailedPayload{SetupRun: failed, PaneID: paneID, Exit: 3}) {
		t.Errorf("setup.failed events = %+v, want one for run %s in %s, exit 3", got, failed, paneID)
	}
	if done, err := Finished(f.st.DB, failed, 0, at.Add(time.Second), f.ws.Path); err != nil || done {
		t.Errorf("Finished again = %v, %v; want nothing recorded", done, err)
	}
	if r, _ := Get(f.st, failed); r.ExitCode == nil || *r.ExitCode != 3 {
		t.Errorf("a second Finished changed the run: %+v", r)
	}

	succeeded, err := Begin(f.st, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := Finished(f.st.DB, succeeded, 0, at, f.ws.Path); err != nil || !done {
		t.Fatalf("Finished = %v, %v; want it recorded", done, err)
	}
	if r, _ := Get(f.st, succeeded); r.LockfileHashes["uv.lock"] == "" {
		t.Errorf("the run that succeeded = %+v, want uv.lock's hash", r)
	}
	if got := failedEvents(t, f.st); len(got) != 1 {
		t.Errorf("setup.failed events = %+v, want only the failed run's", got)
	}
}

// RunScript runs the commands with no store: the setup window's process
// runs it, and writes the log wispd named.
func TestRunScriptWritesTheLogItIsGiven(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "logs", "setup.log")
	var out bytes.Buffer
	code, err := RunScript(context.Background(), []string{"echo one", "exit 4", "echo never"}, scripts.Env{WorktreePath: dir}, log, &out)
	if err != nil || code != 4 {
		t.Fatalf("RunScript = %d, %v; want 4", code, err)
	}
	got, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != out.String() || !strings.Contains(out.String(), "one\n") || strings.Contains(out.String(), "never") {
		t.Errorf("out %q, log %q; want the same, and the run stopped at exit 4", out.String(), got)
	}
}

// The lock is a file wispd names (LockFile), which the process that runs
// the commands holds by its path (Hold), as Lock holds it.
func TestHoldTakesTheLockLockFileNames(t *testing.T) {
	f := newFixture(t)
	release, err := Hold(LockFile(f.st, f.ws.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !Locked(f.st, f.ws.ID) {
		t.Error("not locked while Hold holds the lock file")
	}
	if _, err := Lock(f.st, f.ws.ID); !errors.Is(err, ErrRunning) {
		t.Errorf("Lock while Hold holds it = %v, want ErrRunning", err)
	}
	release()
	if Locked(f.st, f.ws.ID) {
		t.Error("locked after release")
	}
}
