package api_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// agentOutside is the environment of an agent outside any task: it has no
// scope, so wispd refuses it every task's setup.
var agentOutside = map[string]string{"AI_AGENT": "claude-code"}

// setupConfig gives the fixture's wispd a setup command, and a config key
// it warns of.
func (d daemon) setupConfig(t *testing.T) {
	t.Helper()
	path := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("bogus = 1\nsetup = [\"true\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// worktreeOf is the fixture's worktree address names.
func (d daemon) worktreeOf(t *testing.T, name, repo string) *task.Worktree {
	t.Helper()
	st, err := sqlite.Open(d.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tk, err := task.FindTask(st, name)
	if err != nil || tk == nil {
		t.Fatalf("task %s: %v, %v", name, tk, err)
	}
	ws, err := task.Members(st, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range ws {
		if w.RepoName == repo {
			return w
		}
	}
	t.Fatalf("%s has no %s", name, repo)
	return nil
}

// beginRun begins a setup run of name's repo, as wisp setup does.
func (d daemon) beginRun(t *testing.T, name, repo string) runs.ID {
	t.Helper()
	w := d.worktreeOf(t, name, repo)
	st, err := sqlite.Open(d.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id, err := runs.Begin(st, &runs.Target{ID: w.ID, TaskID: w.TaskID.Qid(), Label: w.Qualified(), Path: w.Path})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// runOf reads setup run id.
func (d daemon) runOf(t *testing.T, id runs.ID) *runs.Run {
	t.Helper()
	st, err := sqlite.Open(d.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := runs.Get(st, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// action posts a setup run's moment as the caller env says.
func (d daemon) action(id runs.ID, action string, env map[string]string, in, out any) error {
	return post(d.clientWithEnv(env), wire.SetupAction(string(id), action), in, out)
}

// Each of a setup run's moments is checked as task/setup on the run's
// task: an agent with no scope is refused finished, retry and closed, and
// the run stays as it was.
func TestASetupRunsMomentsFollowTheScopeTable(t *testing.T) {
	d := fixture(t)
	d.setupConfig(t)
	id := d.beginRun(t, "feat-x", "backend")
	for action, in := range map[string]any{
		wire.SetupFinishedAction: wire.SetupFinished{Exit: 3},
		wire.SetupRetryAction:    struct{}{},
		wire.SetupClosedAction:   struct{}{},
	} {
		var out wire.SetupRun
		if err := d.action(id, action, agentOutside, in, &out); !isCode(err, errs.RefusedForAgent) {
			t.Errorf("an agent's %s = %v, want refused", action, err)
		}
	}
	if r := d.runOf(t, id); r.Finished() {
		t.Errorf("a refused finished ended the run: %+v", r)
	}
}

// A retry begins the next run only after the run it retries ended, and
// only while that run is its worktree's latest: a second retry of one
// run, as from two windows, begins nothing.
func TestARetryNeedsTheLatestFinishedRun(t *testing.T) {
	d := fixture(t)
	d.setupConfig(t)
	id := d.beginRun(t, "feat-x", "backend")
	var next wire.SetupRun
	if err := d.action(id, wire.SetupRetryAction, nil, struct{}{}, &next); !isCode(err, errs.Conflict) {
		t.Errorf("a retry of a run still going = %+v, %v; want a conflict", next, err)
	}
	if err := d.action(id, wire.SetupFinishedAction, nil, wire.SetupFinished{Exit: 3}, &wire.Said{}); err != nil {
		t.Fatal(err)
	}
	if err := d.action(id, wire.SetupRetryAction, nil, struct{}{}, &next); err != nil || next.ID == "" || next.ID == string(id) {
		t.Fatalf("a retry of the failed run = %+v, %v; want the next run", next, err)
	}
	var again wire.SetupRun
	if err := d.action(id, wire.SetupRetryAction, nil, struct{}{}, &again); !isCode(err, errs.Conflict) {
		t.Errorf("a second retry of the same run = %+v, %v; want a conflict", again, err)
	}
}

// A run that is gone (its worktree was removed, and its runs with it)
// is a conflict, which the process running it doesn't try again for,
// not a miss.
func TestAGoneSetupRunIsAConflict(t *testing.T) {
	d := fixture(t)
	gone := qid.NewOf[qid.SetupRun](now)
	for ref, named := range map[string]string{string(gone): gone.DisplayID(), "aaaaaaaa": "aaaaaaaa"} {
		err := post(d.client(d.home, "", ""), wire.SetupAction(ref, wire.SetupFinishedAction), wire.SetupFinished{Exit: 0}, &wire.Said{})
		if !isCode(err, errs.Conflict) || !strings.Contains(err.Error(), "setup run "+named+": ") {
			t.Errorf("finished of %s = %v, want a conflict naming the run", ref, err)
		}
	}
}

// The config's warnings come first even when the task has no worktree to
// set up.
func TestSetupSaysTheConfigsWarningsWithNoWorktrees(t *testing.T) {
	d := fixture(t, func(st *sqlite.Store) {
		tasktest.MustMakeTask(t, st, "empty", filepath.Join(t.TempDir(), "empty"), now, "")
	})
	d.setupConfig(t)
	var steps wire.SetupSteps
	if err := post(d.client(d.home, "", ""), wire.PathSetupTask, wire.SetupTask{TaskRef: wire.TaskRef{Ref: "empty"}}, &steps); err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, s := range steps.Steps {
		for _, l := range s.Lines {
			said = append(said, l.Text)
		}
	}
	if want := `wisp: warning: unknown config key "bogus"`; fmt.Sprint(said) != fmt.Sprint([]string{want}) {
		t.Errorf("setup of a task with no worktrees said %q, want %q", said, want)
	}
}

// A setup wisp setup runs in your terminal begins only while the session
// still doesn't run: one that started since wispd answered the step is a
// conflict, and begins no run.
func TestSetupHereOnceTheSessionRunsIsAConflict(t *testing.T) {
	label := fmt.Sprintf("wisp-api-%d", os.Getpid())
	t.Setenv("WISP_TMUX_SOCKET", label)
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	t.Cleanup(func() {
		if err := tmux.KillServer(); err != nil && !errors.Is(err, tmux.ErrNoServer) {
			t.Errorf("ending the test's tmux server: %v", err)
		}
		_ = os.Remove(filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), label)) // its socket
	})
	d := fixture(t)
	d.setupConfig(t)
	w := d.worktreeOf(t, "other", "backend")
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: w.SessionName(), Window: "shell", Dir: d.home}); err != nil {
		t.Fatal(err)
	}
	var run wire.SetupRun
	err := post(d.client(d.home, "", ""), wire.PathSetupTask, wire.SetupTask{TaskRef: wire.TaskRef{Ref: "other/backend"}, Here: true}, &run)
	if !isCode(err, errs.Conflict) {
		t.Errorf("setup here with the session running = %+v, %v; want a conflict", run, err)
	}
	st, err := sqlite.Open(d.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if r, err := runs.Latest(st, w.ID); err != nil || r != nil {
		t.Errorf("other/backend's latest run = %+v, %v; want none begun", r, err)
	}
}

// wisp setup --wait reads only the worktree's setup (GET /v1/setup?ref=):
// where its latest run stands, the worktree's address and the run's log. A task with no
// worktrees has nothing to wait for; a task of two names none.
func TestSetupStateReadsOneWorktreesSetup(t *testing.T) {
	d := fixture(t, func(st *sqlite.Store) {
		tasktest.MustMakeTask(t, st, "empty", filepath.Join(t.TempDir(), "empty"), now, "")
	})
	d.setupConfig(t)
	state := func(ref string) (wire.SetupState, error) {
		var got wire.SetupState
		err := d.get(t, d.home, wire.PathSetupState+"?ref="+url.QueryEscape(ref), &got)
		return got, err
	}
	if got, err := state("other"); err != nil || got != (wire.SetupState{State: "not run", Address: "other/backend"}) {
		t.Errorf("other's setup = %+v, %v; want not run", got, err)
	}
	id := d.beginRun(t, "other", "backend")
	if err := d.action(id, wire.SetupFinishedAction, nil, wire.SetupFinished{Exit: 3}, &wire.Said{}); err != nil {
		t.Fatal(err)
	}
	want := wire.SetupState{State: "failed", Address: "other/backend", Log: d.runOf(t, id).LogPath}
	if got, err := state("other/backend"); err != nil || got != want {
		t.Errorf("other/backend's setup = %+v, %v; want %+v", got, err, want)
	}
	if got, err := state("empty"); err != nil || got != (wire.SetupState{State: "not run"}) {
		t.Errorf("empty's setup = %+v, %v; want not run", got, err)
	}
	if _, err := state("feat-x"); !isCode(err, errs.Usage) || !strings.Contains(err.Error(), "feat-x has more than one worktree") {
		t.Errorf("feat-x's setup = %v, want the usage error", err)
	}
}

// A start posted for a run that ended is a conflict: the run keeps its
// script and pane, and its window isn't marked working with no end to
// follow.
func TestStartingASetupRunThatEndedIsAConflict(t *testing.T) {
	d := fixture(t)
	d.setupConfig(t)
	id := d.beginRun(t, "feat-x", "backend")
	start := wire.SetupStarted{TaskRef: wire.TaskRef{Ref: "feat-x/backend"}}
	if err := d.action(id, wire.SetupStartedAction, nil, start, &wire.SetupRun{}); err != nil {
		t.Fatalf("the run's start = %v", err)
	}
	if err := d.action(id, wire.SetupFinishedAction, nil, wire.SetupFinished{Exit: 0}, &wire.Said{}); err != nil {
		t.Fatal(err)
	}
	ended := d.runOf(t, id)
	err := d.action(id, wire.SetupStartedAction, nil, start, &wire.SetupRun{})
	if !isCode(err, errs.Conflict) || !strings.Contains(err.Error(), "setup run "+id.DisplayID()+" has ended") {
		t.Errorf("a start of the ended run = %v, want a conflict saying it ended", err)
	}
	if r := d.runOf(t, id); !r.Finished() || !reflect.DeepEqual(r, ended) {
		t.Errorf("the refused start changed the run: %+v, was %+v", r, ended)
	}
}

// A setup run's end posted live as a wisp hook is refused, whoever posts
// it: only the spool's replay applies that envelope, and a live end goes
// to /v1/setup/{id}/finished, which checks task/setup.
func TestALiveSetupEndHookIsRefused(t *testing.T) {
	d := fixture(t)
	d.setupConfig(t)
	id := d.beginRun(t, "feat-x", "backend")
	payload, err := json.Marshal(wire.SetupFinishedEvent{Run: string(id), SetupFinished: wire.SetupFinished{Exit: 0}})
	if err != nil {
		t.Fatal(err)
	}
	env, err := wire.NewEnvelope(wire.HarnessWisp, wire.EventSetupFinished, payload, now)
	if err != nil {
		t.Fatal(err)
	}
	for who, c := range map[string]*client.Client{"you": d.client(d.home, "", ""), "an agent": d.clientWithEnv(agentOutside)} {
		err := post(c, wire.PathHooks+wire.HarnessWisp, env, &wire.HookAnswer{})
		if !isCode(err, errs.Usage) || !strings.Contains(err.Error(), "/v1/setup/{id}/finished") {
			t.Errorf("%s posting a setup run's end as a hook = %v, want refused", who, err)
		}
	}
	if r := d.runOf(t, id); r.Finished() {
		t.Errorf("a refused hook ended the run: %+v", r)
	}
}
