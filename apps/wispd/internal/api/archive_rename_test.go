package api_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/apps/wispd"
	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-orchestration/archive"
	"wisp/lib/domain-orchestration/rename"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/git/gittest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// postAs posts in to path from cwd, with env as the client's environment
// (its headers: AI_AGENT, a token), into started.
func (d daemon) postAs(path, cwd string, env map[string]string, in any) (wire.Started, error) {
	c := client.New(d.paths.Socket, client.WithBuild(build), client.WithCwd(cwd),
		client.WithEnv(func(k string) string { return env[k] }))
	var got wire.Started
	err := post(c, path, in, &got)
	return got, err
}

// callerEnv is the environment of a caller outside tmux.
func (d daemon) callerEnv() wire.RunCommand {
	return wire.RunCommand{Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + d.home}}
}

// archiveOf and renameOf are the requests of wisp archive ref and wisp
// rename ref to.
func (d daemon) archiveOf(ref string) wire.ArchiveTask {
	return wire.ArchiveTask{RunCommand: d.callerEnv(), TaskRef: wire.TaskRef{Ref: ref}}
}

func (d daemon) renameOf(ref, to string) wire.RenameTask {
	return wire.RenameTask{RunCommand: d.callerEnv(), TaskRef: wire.TaskRef{Ref: ref}, To: to}
}

// An archive and a rename of a task that doesn't exist are not found, as
// wisp archive and wisp rename say, after the config's warnings, as they
// said them before their error when they read config.toml themselves.
func TestAnArchiveOrRenameOfNoTaskIsNotFoundAfterTheConfigsWarnings(t *testing.T) {
	d := fixture(t)
	path := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("bogus = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := wire.Line{Text: `wisp: warning: unknown config key "bogus"`, Stream: wire.StreamErr}
	for path, in := range map[string]any{wire.PathArchiveTask: d.archiveOf("nosuch"), wire.PathRenameTask: d.renameOf("nosuch", "y")} {
		_, err := d.postAs(path, d.home, nil, in)
		var we *wire.Error
		if !errors.As(err, &we) || we.Code != string(errs.NotFound) || len(we.Lines) != 1 || we.Lines[0] != want {
			t.Errorf("%s nosuch = %+v, want not found after %+v", path, err, want)
		}
	}
}

// An agent's archive or rename is checked as the agent: one of a task
// outside its scope is refused through the route, before anything
// changes.
func TestAnAgentsArchiveOrRenameOutsideItsScopeIsRefused(t *testing.T) {
	d := fixture(t)
	agent := map[string]string{"AI_AGENT": "claude-code"}
	for path, in := range map[string]any{wire.PathArchiveTask: d.archiveOf("feat-x"), wire.PathRenameTask: d.renameOf("feat-x", "feat-y")} {
		_, err := d.postAs(path, d.home, agent, in)
		var we *wire.Error
		if !errors.As(err, &we) || we.Code != string(errs.RefusedForAgent) {
			t.Errorf("an agent's %s of feat-x = %v, want refused", path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(d.tasksDir, "feat-x", "backend")); err != nil {
		t.Errorf("feat-x's backend moved: %v", err)
	}
}

// wisp archive and wisp rename run in wispd: each starts its run there,
// which the caller watches to its end. other has a session record, as
// wisp add makes, for the rename to rename.
func TestAnArchiveAndARenameRunInWispd(t *testing.T) {
	d := fixture(t, func(st *sqlite.Store) {
		ws, err := task.List(st)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range ws {
			if w.Name == "other" {
				if _, err := session.Create(st.DB, w.TaskID.Qid(), "other"); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
	got, err := d.postAs(wire.PathArchiveTask, d.home, nil, d.archiveOf("feat-x"))
	if err != nil {
		t.Fatal(err)
	}
	if got.InOwnSession {
		t.Errorf("Started = %+v, want it watched", got)
	}
	if state, _ := lastOf(watched(t, d, got.ID)); state != string(run.Completed) {
		t.Fatalf("the archive ended %s, want completed", state)
	}

	got, err = d.postAs(wire.PathRenameTask, d.home, nil, d.renameOf("other", "other-y"))
	if err != nil {
		t.Fatal(err)
	}
	if state, end := lastOf(watched(t, d, got.ID)); state != string(run.Completed) {
		t.Fatalf("the rename ended %s (%+v), want completed", state, end)
	}
	if _, err := os.Stat(filepath.Join(d.tasksDir, "other-y", "backend")); err != nil {
		t.Errorf("other's folder didn't move: %v", err)
	}
}

// watched is the updates of a watch of the run id, to its end.
func watched(t *testing.T, d daemon, id string) []wire.RunUpdate {
	t.Helper()
	_, _, us := d.watch(t, id)
	return us
}

// An archive or a rename that meets an interrupted run of its kind on its
// task resumes it, as a start resumes its task's holder (runner.Meet), and
// is told the task is busy, with wispd as the run's owner.
func TestAnArchiveOrRenameMeetsAnInterruptedRunOfItsTaskByResumingIt(t *testing.T) {
	for i, c := range []struct {
		workflow string
		version  int
		step     string
		path     string
		in       func(daemon) any
		ends     run.State
	}{
		{archive.Name, archive.Version, "archive", wire.PathArchiveTask, func(d daemon) any { return d.archiveOf("feat-x") }, run.Failed},
		{rename.Name, rename.Version, "move", wire.PathRenameTask, func(d daemon) any { return d.renameOf("feat-x", "feat-y") }, run.Parked},
	} {
		id := qidtest.ID[qid.Run](uint64(50 + i))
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
		// Its step has no input to work from, so once resumed it can't
		// run, and nothing changes: archive's fails, and rename's move,
		// which can't tell whether it happened, parks.
		held := run.Run{ID: id, DisplayID: id.DisplayID(), Workflow: c.workflow, Version: c.version,
			TaskID: feat.Qid(), Task: "feat-x", Caller: actor.Actor{Kind: actor.User}, State: run.Running,
			Owner: dead, Epoch: 1, Env: []string{"PATH=" + os.Getenv("PATH")}, StartedAt: at, UpdatedAt: at,
			Activities: []activity.Row{{Seq: 1, Name: c.step, Kind: activity.Checked, State: activity.Pending}}}
		if err := run.Insert(st.DB, held); err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		_, err = d.postAs(c.path, d.home, nil, c.in(d))
		var we *wire.Error
		want := fmt.Sprintf("feat-x is busy: %s run %s (pid %d)", c.workflow, id.DisplayID(), os.Getpid())
		if !errors.As(err, &we) || we.Code != string(errs.Conflict) || we.Message != want {
			t.Errorf("the next %s = %v, want %q", c.workflow, err, want)
		}
		if state, end := lastOf(watched(t, d, string(id.Qid()))); state != string(c.ends) {
			t.Errorf("the %s cut short ended %q (%+v), want %s", c.workflow, state, end, c.ends)
		}
	}
}

// A refused rename --branch says the branch it keeps before its refusal,
// after the config's warnings, as wisp rename said it before the
// collisions it refused. other's backend is a worktree on a branch of
// another name, and feat-x, the new name, is taken.
func TestARefusedBranchRenameSaysTheBranchItKeeps(t *testing.T) {
	d := fixture(t)
	path := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("bogus = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, clone, _ := gittest.RemoteRepos(t)
	wt := filepath.Join(d.tasksDir, "other", "backend")
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, clone, "worktree", "add", "-q", "-b", "elsewhere", wt, "main")
	in := d.renameOf("other", "feat-x")
	in.Branch = true
	_, err := d.postAs(wire.PathRenameTask, d.home, nil, in)
	want := []wire.Line{
		{Text: `wisp: warning: unknown config key "bogus"`, Stream: wire.StreamErr},
		{Text: "wisp: backend/other's branch is elsewhere, not other; it keeps it", Stream: wire.StreamErr},
	}
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.Conflict) || !reflect.DeepEqual(we.Lines, want) {
		t.Errorf("rename other feat-x --branch = %+v, want a conflict after %+v", err, want)
	}
}

// A start that wispd refuses once Prepare has planned it says what
// Prepare said first, as the command said it before its run: here a
// rename --branch that keeps a branch, whose checks outlast the time
// wispd answers a start in.
func TestAStartRefusedAfterItsChecksSaysWhatTheChecksSaid(t *testing.T) {
	d := fixtureWith(t, func(o *wispd.Options) { o.StartWithin = time.Nanosecond })
	_, clone, _ := gittest.RemoteRepos(t)
	wt := filepath.Join(d.tasksDir, "other", "backend")
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, clone, "worktree", "add", "-q", "-b", "elsewhere", wt, "main")
	in := d.renameOf("other", "other-y")
	in.Branch = true
	_, err := d.postAs(wire.PathRenameTask, d.home, nil, in)
	want := []wire.Line{{Text: "wisp: backend/other's branch is elsewhere, not other; it keeps it", Stream: wire.StreamErr}}
	var we *wire.Error
	if !errors.As(err, &we) || !strings.Contains(we.Message, "so wispd started nothing") || !reflect.DeepEqual(we.Lines, want) {
		t.Errorf("a slow rename other other-y --branch = %+v, want started nothing after %+v", err, want)
	}
}
