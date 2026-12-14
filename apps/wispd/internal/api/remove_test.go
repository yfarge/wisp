package api_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/apps/wispd"
	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-orchestration/remove"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// removeAs posts in to POST /v1/tasks/remove from cwd, with env as the
// client's environment (its headers: AI_AGENT, a token), into started.
func (d daemon) removeAs(cwd string, env map[string]string, in wire.RemoveTask) (wire.Started, error) {
	c := client.New(d.paths.Socket, client.WithBuild(build), client.WithCwd(cwd),
		client.WithEnv(func(k string) string { return env[k] }))
	var got wire.Started
	if in.Env == nil {
		in.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + d.home}
	}
	err := post(c, wire.PathRemoveTask, in, &got)
	return got, err
}

// A remove of a task that doesn't exist is not found, as wisp remove says.
func TestARemoveOfNoTaskIsNotFound(t *testing.T) {
	d := fixture(t)
	_, err := d.removeAs(d.home, nil, wire.RemoveTask{TaskRef: wire.TaskRef{Ref: "nosuch"}})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.NotFound) {
		t.Errorf("remove nosuch = %v, want not found", err)
	}
}

// An agent's remove is checked as the agent: one of a task outside its
// scope is refused through the route, before anything changes.
func TestAnAgentsRemoveOutsideItsScopeIsRefused(t *testing.T) {
	d := fixture(t)
	_, err := d.removeAs(d.home, map[string]string{"AI_AGENT": "claude-code"}, wire.RemoveTask{TaskRef: wire.TaskRef{Ref: "feat-x"}})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.RefusedForAgent) || !strings.Contains(we.Message, "agents can't") {
		t.Errorf("an agent's remove of feat-x = %v, want refused", err)
	}
	if _, err := os.Stat(d.tasksDir + "/feat-x/backend"); err != nil {
		t.Errorf("feat-x's backend went: %v", err)
	}
}

// The config is read for each remove: one that won't load is today's
// error.
func TestARemoveReadsTheConfigItRuns(t *testing.T) {
	d := fixture(t)
	path := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tasks_dir = [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := d.removeAs(d.home, nil, wire.RemoveTask{TaskRef: wire.TaskRef{Ref: "feat-x"}})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.Internal) || !strings.HasPrefix(we.Message, "failed to load config: ") {
		t.Errorf("remove with a broken config = %v, want failed to load config", err)
	}
}

// A remove whose checks outlast the time wispd answers a start in starts
// nothing: the client, which waits a little longer, has the error, and no
// run goes on that it doesn't know of.
func TestARemoveWhoseChecksTakeTooLongStartsNothing(t *testing.T) {
	d := fixtureWith(t, func(o *wispd.Options) { o.StartWithin = 100 * time.Millisecond })
	real, err := stdio.LookPath(context.Background(), "git")
	if err != nil {
		t.Skip("no git")
	}
	// Every git the checks run takes a while; teardown would fail, so a
	// run that started anyway would only be undone.
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "git.log")
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" >> %s\nsleep 0.3\nexec %s \"$@\"\n", log, real)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("teardown = [\"exit 3\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "HOME=" + d.home}
	_, err = d.removeAs(d.home, nil, wire.RemoveTask{RunCommand: wire.RunCommand{Env: env}, TaskRef: wire.TaskRef{Ref: "feat-x"}, Force: true})
	var we *wire.Error
	const want = "wisp remove's checks took longer than 100ms, so wispd started nothing: run it again"
	if !errors.As(err, &we) || we.Message != want {
		t.Errorf("a slow remove = %v, want %q", err, want)
	}
	if b, _ := os.ReadFile(log); len(b) == 0 {
		t.Fatal("the checks ran no git")
	}
	st, err := sqlite.Open(d.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if rs, err := run.List(st.DB, true); err != nil || len(rs) != 0 {
		t.Errorf("runs = %+v (%v), want none started", rs, err)
	}
}

// The client waits for a start longer than wispd takes to answer one, so
// it has wispd's answer, a run's or that it started none.
func TestTheClientWaitsLongerForAStartThanWispdTakes(t *testing.T) {
	if client.StartBudget < wire.StartWithin+10*time.Second {
		t.Errorf("the client waits %v for a start, wispd answers within %v: want 10 s more", client.StartBudget, wire.StartWithin)
	}
}

// A remove wispd refuses says the config's warnings first, as wisp remove
// did before its error when it read config.toml itself.
func TestARefusedRemoveSaysTheConfigsWarningsFirst(t *testing.T) {
	d := fixture(t)
	path := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("bogus = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := d.removeAs(d.home, nil, wire.RemoveTask{TaskRef: wire.TaskRef{Ref: "nosuch"}})
	var we *wire.Error
	want := []wire.Line{{Text: `wisp: warning: unknown config key "bogus"`, Stream: wire.StreamErr}}
	if !errors.As(err, &we) || we.Code != string(errs.NotFound) || len(we.Lines) != 1 || we.Lines[0] != want[0] {
		t.Errorf("remove nosuch = %+v, want not found after %+v", err, want)
	}
}

// A remove that meets an interrupted remove of its task resumes it, as a
// start resumes its task's holder (runner.Meet), and is told the task is
// busy, with wispd as the run's owner.
func TestARemoveMeetsAnInterruptedRemoveOfItsTaskByResumingIt(t *testing.T) {
	id := qidtest.ID[qid.Run](42)
	dead := run.Owner{PID: 999999, Started: "Thu Jan  1 00:00:00 1970"}
	d := fixture(t)
	st, err := sqlite.Open(d.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := task.List(st)
	if err != nil {
		t.Fatal(err)
	}
	var feat task.ID
	for _, w := range ws {
		if w.Name == "feat-x" {
			feat = w.TaskID
		}
	}
	at := now.Add(-time.Hour)
	// Its step has no input to work from, so once resumed it fails before
	// anything changes, and is undone.
	held := run.Run{ID: id, DisplayID: id.DisplayID(), Workflow: remove.Name, Version: remove.Version,
		TaskID: feat.Qid(), Task: "feat-x", Caller: actor.Actor{Kind: actor.User}, State: run.Running,
		Owner: dead, Epoch: 1, Env: []string{"PATH=" + os.Getenv("PATH")}, StartedAt: at, UpdatedAt: at,
		Activities: []activity.Row{{Seq: 1, Name: "teardown:backend", Kind: activity.Unchecked, State: activity.Pending}}}
	if err := run.Insert(st.DB, held); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = d.removeAs(d.home, nil, wire.RemoveTask{TaskRef: wire.TaskRef{Ref: "feat-x"}, Force: true})
	var we *wire.Error
	want := fmt.Sprintf("feat-x is busy: remove run %s (pid %d)", id.DisplayID(), os.Getpid())
	if !errors.As(err, &we) || we.Code != string(errs.Conflict) || we.Message != want {
		t.Errorf("the next remove = %v, want %q", err, want)
	}
	if _, _, us := d.watch(t, string(id.Qid())); func() string { s, _ := lastOf(us); return s }() == "running" {
		t.Errorf("the remove cut short still runs: %+v", us)
	}
}
