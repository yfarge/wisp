package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"wisp/apps/wispd"
	"wisp/apps/wispd/internal/api"
	"wisp/apps/wispd/internal/runner"
	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/common/testenv"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// Gather asks tmux what runs. Every tmux call goes to the -L name
// <tempdir>/no-server, where no server runs and none can start, never to
// yours. The test binary drops your shell's agent, tmux and state
// variables (testenv.ShellVars).
func TestMain(m *testing.M) {
	testenv.UnsetShellVars()
	dir, err := os.MkdirTemp("", "wisp-api-test-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("WISP_TMUX_SOCKET", filepath.Join(dir, "no-server")); err != nil {
		panic(err)
	}
	code := testenv.Run(m)
	os.RemoveAll(dir)
	os.Exit(code)
}

const build = "b-test"

// now is the daemon's clock in these tests.
var now = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

// socket is the tmux server the daemon's Session knows panes of: its own.
const socket = "/tmp/tmux-test/default"

// live is the one run owner the daemon's Alive says still runs.
var live = run.Owner{PID: 100, Started: "Sat Dec 12 09:00:00 2026"}

// daemon is an in-process wispd over a store the test seeded.
type daemon struct {
	paths    client.Paths
	home     string
	tasksDir string
}

// fixture seeds a store and starts wispd on it, with the clock at now, the
// owner live alive and every other dead, and pane %1 of tmux server socket
// in feat-x's session. wispd leaves the runs it seeds as they are as it
// starts (ManualResume).
// It has feat-x (backend, frontend), other (backend) and a record from
// the old layout, backend/old, each with its folder on disk.
func fixture(t *testing.T, seed ...func(st *sqlite.Store)) daemon {
	t.Helper()
	return fixtureWith(t, nil, seed...)
}

// fixtureWith is fixture, with wispd's options changed by opt (nil for
// none) before it starts.
func fixtureWith(t *testing.T, opt func(*wispd.Options), seed ...func(st *sqlite.Store)) daemon {
	t.Helper()
	p := clienttest.Paths(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := daemon{paths: p, home: home, tasksDir: filepath.Join(home, ".wisp", "tasks")}

	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	at := now.Add(-time.Hour)
	for name, repos := range map[string][]string{"feat-x": {"backend", "frontend"}, "other": {"backend"}} {
		folder := filepath.Join(d.tasksDir, name)
		for _, r := range repos {
			w := &task.Worktree{Name: name, Repo: "github.com/acme/" + r, RepoName: r, Path: filepath.Join(folder, r), CreatedAt: at}
			tasktest.MustAdd(t, st, w, folder)
			if err := os.MkdirAll(filepath.Join(w.Path, "lib"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	old := &task.Worktree{Name: "old", Repo: "github.com/acme/backend", RepoName: "backend", Path: filepath.Join(home, "old", "backend", "old"), CreatedAt: at}
	tasktest.MustAddOldLayout(t, st, old)
	if err := os.MkdirAll(old.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, s := range seed {
		s(st)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	ready := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	opts := wispd.Options{
		Paths:      p,
		ConfigPath: filepath.Join(home, ".config", "wisp", "config.toml"),
		Home:       home,
		Build:      build,
		UID:        os.Getuid(),
		PID:        os.Getpid(),
		Now:        func() time.Time { return now },
		Alive:      func(o run.Owner) (bool, error) { return o == live, nil },
		Session: func(sock, pane string) string {
			if sock == socket && pane == "%1" {
				return "feat-x"
			}
			return ""
		},
		Logf:  t.Logf,
		Ready: func() { close(ready) },
		// The runs a test stores stay as it stored them: wispd's resuming
		// them as it starts is the runner's tests'.
		ManualResume: true,
	}
	if opt != nil {
		opt(&opts)
	}
	go func() { done <- wispd.Run(ctx, opts) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("wispd stopped with %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("wispd didn't stop within 5 s")
		}
	})
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("wispd stopped before it served: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("wispd didn't serve within 5 s")
	}
	return d
}

// client is a client from cwd, in tmux pane pane of server sock ("" for
// outside tmux).
func (d daemon) client(cwd, sock, pane string) *client.Client {
	env := map[string]string{}
	if sock != "" {
		env["TMUX"], env["TMUX_PANE"] = sock+",123,0", pane
	}
	return client.New(d.paths.Socket, client.WithBuild(build), client.WithCwd(cwd),
		client.WithEnv(func(k string) string { return env[k] }))
}

// get reads path from cwd, outside tmux, into out.
func (d daemon) get(t *testing.T, cwd, path string, out any) error {
	t.Helper()
	return d.getIn(t, cwd, "", "", path, out)
}

// getIn reads path from cwd, in tmux pane pane of server sock, into out.
func (d daemon) getIn(t *testing.T, cwd, sock, pane, path string, out any) error {
	t.Helper()
	return d.client(cwd, sock, pane).Do(context.Background(), 5*time.Second, http.MethodGet, path, nil, out)
}

// status is the status of GET path and its body.
func (d daemon) status(t *testing.T, path string) (int, []byte) {
	t.Helper()
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dl net.Dialer
		return dl.DialContext(ctx, "unix", d.paths.Socket)
	}}}
	req, err := http.NewRequest(http.MethodGet, "http://wispd"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(wire.HeaderBuild, build)
	req.Header.Set(wire.HeaderAPI, strconv.Itoa(wire.API))
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTasksListsEveryItem(t *testing.T) {
	d := fixture(t)
	var got wire.Tasks
	if err := d.get(t, d.home, wire.PathTasks, &got); err != nil {
		t.Fatal(err)
	}

	st, err := sqlite.OpenCurrent(d.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f, err := view.New(st, d.tasksDir).Gather(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := wire.Tasks{Tasks: []wire.Task{}}
	for _, it := range view.Assemble(f, now) {
		want.Tasks = append(want.Tasks, api.TaskOf(it))
	}
	if len(want.Tasks) != 3 {
		t.Fatalf("in-process: %d items, want 3 (feat-x, other, backend/old)", len(want.Tasks))
	}
	if g, w := asJSON(t, got), asJSON(t, want); g != w {
		t.Errorf("GET /v1/tasks:\n%s\nwant (in-process):\n%s", g, w)
	}
}

func TestTaskResolvesByNameAddressAndCwd(t *testing.T) {
	d := fixture(t)
	feat := filepath.Join(d.tasksDir, "feat-x")
	tests := []struct {
		name, ref, cwd, pane string
		worktree             string // the repo the reply names, "" for none
	}{
		{"by name", "feat-x", d.home, "", ""},
		{"by address", "feat-x/backend", d.home, "", "backend"},
		{"by an escaped address", url.PathEscape("feat-x/backend"), d.home, "", "backend"},
		{"by cwd", "", filepath.Join(feat, "frontend", "lib"), "", ""},
		{"by the pane's session", "", d.home, "%1", ""},
		{"a bare repo in the task you're in", "backend", filepath.Join(feat, "frontend"), "", "backend"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got wire.TaskInfo
			if err := d.getIn(t, tt.cwd, socket, tt.pane, wire.PathTask+tt.ref, &got); err != nil {
				t.Fatal(err)
			}
			if got.Task.Name != "feat-x" || len(got.Task.Repos) != 2 {
				t.Fatalf("task %q with %d repos, want feat-x with 2", got.Task.Name, len(got.Task.Repos))
			}
			want := ""
			for _, r := range got.Task.Repos {
				if tt.worktree != "" && r.Repo == tt.worktree {
					want = r.ID
				}
			}
			if got.Worktree != want {
				t.Errorf("worktree %q, want %q (%s)", got.Worktree, want, tt.worktree)
			}
		})
	}
	// Outside every task, from a pane in no task's session, there's none.
	var got wire.TaskInfo
	err := d.getIn(t, d.home, socket, "%2", wire.PathTask, &got)
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.CodeNotFound || we.Message != "you're not in a task; name one" {
		t.Errorf("from outside: %v", err)
	}
}

// Pane ids repeat across tmux servers: a pane of another server than
// wispd's has no session, and the folder alone decides.
func TestAPaneOfAnotherTmuxServerHasNoSession(t *testing.T) {
	d := fixture(t)
	const other = "/tmp/tmux-test/other"
	var got wire.TaskInfo
	err := d.getIn(t, d.home, other, "%1", wire.PathTask, &got)
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.CodeNotFound || we.Message != "you're not in a task; name one" {
		t.Errorf("from %%1 of another server, outside every task: %v", err)
	}
	if err := d.getIn(t, filepath.Join(d.tasksDir, "other", "backend"), other, "%1", wire.PathTask, &got); err != nil || got.Task.Name != "other" {
		t.Errorf("from %%1 of another server, in other's folder: %q, %v; want other", got.Task.Name, err)
	}
	// A pane without TMUX is a stale copy: no session either.
	c := client.New(d.paths.Socket, client.WithBuild(build), client.WithCwd(d.home),
		client.WithEnv(func(k string) string {
			if k == "TMUX_PANE" {
				return "%1"
			}
			return ""
		}))
	err = c.Do(context.Background(), 5*time.Second, http.MethodGet, wire.PathTask, nil, &got)
	if !errors.As(err, &we) || we.Code != wire.CodeNotFound {
		t.Errorf("from TMUX_PANE %%1 with no TMUX: %v", err)
	}
}

func TestTaskNotFoundKeepsItsText(t *testing.T) {
	d := fixture(t)
	code, body := d.status(t, wire.PathTask+"nope")
	var we wire.Error
	if err := json.Unmarshal(body, &we); err != nil {
		t.Fatalf("%d %s: %v", code, body, err)
	}
	if code != http.StatusNotFound || we.Code != wire.CodeNotFound || we.Message != "no task called nope" {
		t.Errorf("GET %snope: %d %+v, want 404 not_found %q", wire.PathTask, code, we, "no task called nope")
	}
	// The old order is usage, 400, with its hint.
	code, body = d.status(t, wire.PathTask+"backend/feat-x")
	if err := json.Unmarshal(body, &we); err != nil {
		t.Fatalf("%d %s: %v", code, body, err)
	}
	if code != http.StatusBadRequest || we.Code != "usage" || we.Message != "backend/feat-x is the old order: use feat-x/backend" {
		t.Errorf("GET %sbackend/feat-x: %d %+v", wire.PathTask, code, we)
	}
}

// runAt is run n, of task n, in state, started n minutes after an hour
// before now, with one activity.
func runAt(n uint64, state run.State, owner run.Owner) run.Run {
	id := qidtest.ID[qid.Run](n)
	started := now.Add(-time.Hour).Add(time.Duration(n) * time.Minute)
	r := run.Run{
		ID: id, DisplayID: id.DisplayID(), Workflow: "remove", Version: 1, // left as stored (ManualResume)
		TaskID: qidtest.ID[qid.Task](n).Qid(), Task: fmt.Sprintf("T%d", n), Caller: actor.Actor{Kind: actor.User},
		State: state, Owner: owner, StartedAt: started, UpdatedAt: started,
		Activities: []activity.Row{{Seq: 1, Name: "records", Kind: activity.Local, State: activity.Started, StartedAt: started}},
	}
	if state == run.Completed {
		r.EndedAt = started.Add(time.Minute)
		r.Activities[0].State = activity.Done
	}
	return r
}

// withRuns seeds a running run with a live owner (1), one whose owner is
// dead (2), and a completed one (3).
func withRuns(t *testing.T) func(st *sqlite.Store) {
	return func(st *sqlite.Store) {
		for _, r := range []run.Run{
			runAt(1, run.Running, live),
			runAt(2, run.Running, run.Owner{PID: 200, Started: "Sat Dec 12 08:00:00 2026"}),
			runAt(3, run.Completed, run.Owner{}),
		} {
			if err := run.Insert(st.DB, r); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func runIDs(rs []wire.Run) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.DisplayID+" "+r.State)
	}
	return out
}

func TestRunsListsUnfinishedAndAll(t *testing.T) {
	d := fixture(t, withRuns(t))
	id := func(n uint64) string { return qidtest.ID[qid.Run](n).DisplayID() }
	var got wire.Runs
	if err := d.get(t, d.home, wire.PathRuns, &got); err != nil {
		t.Fatal(err)
	}
	if g, w := fmt.Sprint(runIDs(got.Runs)), fmt.Sprint([]string{id(2) + " interrupted", id(1) + " running"}); g != w {
		t.Errorf("GET %s: %s, want %s", wire.PathRuns, g, w)
	}
	if err := d.get(t, d.home, wire.PathRuns+"?all=1", &got); err != nil {
		t.Fatal(err)
	}
	if g, w := fmt.Sprint(runIDs(got.Runs)), fmt.Sprint([]string{id(3) + " completed", id(2) + " interrupted", id(1) + " running"}); g != w {
		t.Errorf("GET %s?all=1: %s, want %s", wire.PathRuns, g, w)
	}
	// With no runs at all the list is empty, not null.
	empty := fixture(t)
	code, body := empty.status(t, wire.PathRuns)
	if code != http.StatusOK || !bytes.Equal(bytes.TrimSpace(body), []byte(`{"runs":[]}`)) {
		t.Errorf("GET %s with no runs: %d %s", wire.PathRuns, code, body)
	}
}

func TestRunByDisplayIDAndQid(t *testing.T) {
	d := fixture(t, withRuns(t))
	r := runAt(1, run.Running, live)
	want := runner.RunOf(r, false)
	for _, ref := range []string{r.DisplayID, string(r.ID)} {
		var got wire.Run
		if err := d.get(t, d.home, wire.PathRun+ref, &got); err != nil {
			t.Fatalf("GET %s%s: %v", wire.PathRun, ref, err)
		}
		if g, w := asJSON(t, got), asJSON(t, want); g != w {
			t.Errorf("GET %s%s:\n%s\nwant:\n%s", wire.PathRun, ref, g, w)
		}
	}
}

func TestRunNotFound(t *testing.T) {
	d := fixture(t, withRuns(t))
	code, body := d.status(t, wire.PathRun+"nope")
	var we wire.Error
	if err := json.Unmarshal(body, &we); err != nil {
		t.Fatalf("%d %s: %v", code, body, err)
	}
	if code != http.StatusNotFound || we.Code != wire.CodeNotFound || we.Message != "no workflow run nope" {
		t.Errorf("GET %snope: %d %+v", wire.PathRun, code, we)
	}
}

func TestARunWithADeadOwnerReadsInterrupted(t *testing.T) {
	d := fixture(t, withRuns(t))
	for n, want := range map[uint64]string{1: "running", 2: "interrupted", 3: "completed"} {
		var got wire.Run
		if err := d.get(t, d.home, wire.PathRun+qidtest.ID[qid.Run](n).DisplayID(), &got); err != nil {
			t.Fatal(err)
		}
		if got.State != want {
			t.Errorf("run %d: state %q, want %q", n, got.State, want)
		}
	}
}
