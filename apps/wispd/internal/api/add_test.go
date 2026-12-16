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

	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// addAs posts in to POST /v1/tasks/add from cwd, with env as the client's
// environment (its headers: AI_AGENT, a token), into started.
func (d daemon) addAs(cwd string, env map[string]string, in wire.AddTask) (wire.Started, error) {
	c := client.New(d.paths.Socket, client.WithBuild(build), client.WithCwd(cwd),
		client.WithEnv(func(k string) string { return env[k] }))
	var got wire.Started
	if in.Env == nil {
		in.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + d.home}
	}
	err := post(c, wire.PathAddTask, in, &got)
	return got, err
}

// An add with no name, no repos and no task folder to join is the usage
// line, as wisp add says it: it comes back over the wire coded usage.
func TestAnAddsUsageErrorComesBackAsItIs(t *testing.T) {
	d := fixture(t)
	_, err := d.addAs(d.home, nil, wire.AddTask{})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.Usage) || we.Message != add.Usage {
		t.Errorf("add with no repos = %v, want usage %q", err, add.Usage)
	}
}

// A bad name, to add or to rename to, and an add with no repos from a
// folder in no repo, are refused with no config warnings before them: wisp
// add and wisp rename refused them before they read the config (Decision
// 18). Any other refusal still says them first.
func TestABadNameCarriesNoConfigWarnings(t *testing.T) {
	d := fixture(t)
	path := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("bogus = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nowhere := t.TempDir()
	// The caller's git looks for no repo around the temp folder.
	outside := wire.RunCommand{Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + d.home, "GIT_CEILING_DIRECTORIES=" + filepath.Dir(nowhere)}}
	const badName = "invalid name 'a b': must contain only alphanumeric characters, hyphens, and underscores"
	const noRepo = "wisp add must be run from within a git repository, or name repos with --repos"
	refused := func(what string, err error, want string, lines int) {
		t.Helper()
		we, ok := err.(*wire.Error)
		if !ok || we.Code != string(errs.Usage) || we.Message != want || len(we.Lines) != lines {
			t.Errorf("%s = %+v, want usage %q after %d lines", what, err, want, lines)
		}
	}
	_, err := d.addAs(d.home, nil, wire.AddTask{Name: "a b", Repos: []string{"backend"}})
	refused("add a b", err, badName, 0)
	_, err = d.addAs(nowhere, nil, wire.AddTask{RunCommand: outside, Name: "a b"})
	refused("add a b with no repos from a folder in no repo", err, noRepo, 0)
	_, err = d.addAs(nowhere, nil, wire.AddTask{RunCommand: outside, Name: "x"})
	refused("add x with no repos from a folder in no repo", err, noRepo, 0)
	_, err = d.postAs(wire.PathRenameTask, d.home, nil, d.renameOf("feat-x", "a b"))
	refused("rename feat-x to a b", err, badName, 0)

	_, err = d.addAs(d.home, nil, wire.AddTask{Name: "feat-x", Repos: []string{"backend"}, BriefGiven: true})
	refused("add feat-x with a brief", err, "--brief is only for a new task", 1)
}

// The config is read for each add: one that won't load is today's error.
func TestAnAddReadsTheConfigItRuns(t *testing.T) {
	d := fixture(t)
	path := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tasks_dir = [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := d.addAs(d.home, nil, wire.AddTask{Name: "x", Repos: []string{"backend"}})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.Internal) || !strings.HasPrefix(we.Message, "failed to load config: ") {
		t.Errorf("add with a broken config = %v, want failed to load config", err)
	}
}

// A bad name, or a name with no repos from a folder in no repo, is
// refused before the config is read, as wisp refused it before it read
// config.toml: a config that won't load doesn't hide it.
func TestTheRequestsOwnWordsAreCheckedBeforeTheConfig(t *testing.T) {
	d := fixture(t)
	path := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tasks_dir = [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nowhere := t.TempDir()
	outside := wire.RunCommand{Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + d.home, "GIT_CEILING_DIRECTORIES=" + filepath.Dir(nowhere)}}
	const badName = "invalid name 'a b': must contain only alphanumeric characters, hyphens, and underscores"
	const noRepo = "wisp add must be run from within a git repository, or name repos with --repos"
	refused := func(what string, err error, want string) {
		t.Helper()
		we, ok := err.(*wire.Error)
		if !ok || we.Code != string(errs.Usage) || we.Message != want || len(we.Lines) != 0 {
			t.Errorf("%s with a broken config = %+v, want usage %q", what, err, want)
		}
	}
	_, err := d.addAs(d.home, nil, wire.AddTask{Name: "a b", Repos: []string{"backend"}})
	refused("add a b", err, badName)
	_, err = d.addAs(nowhere, nil, wire.AddTask{RunCommand: outside, Name: "a b"})
	refused("add a b with no repos from a folder in no repo", err, noRepo)
	_, err = d.addAs(nowhere, nil, wire.AddTask{RunCommand: outside, Name: "x"})
	refused("add x with no repos from a folder in no repo", err, noRepo)
	_, err = d.postAs(wire.PathRenameTask, d.home, nil, d.renameOf("feat-x", "a b"))
	refused("rename feat-x to a b", err, badName)
}

// An agent's add is checked as the agent: one to a task outside its
// scope is refused through the route.
func TestAnAgentsAddOutsideItsScopeIsRefused(t *testing.T) {
	d := fixture(t)
	_, err := d.addAs(d.home, map[string]string{"AI_AGENT": "claude-code"}, wire.AddTask{Name: "feat-x", Repos: []string{"frontend"}})
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("an agent's add to feat-x = %v, want refused", err)
	}
}

// Prepare's git reads run with the caller's environment, as the run's
// activities do: the git on the request's PATH answers them.
func TestAnAddsGitReadsUseTheCallersEnvironment(t *testing.T) {
	d := fixture(t)
	real, err := stdio.LookPath(context.Background(), "git")
	if err != nil {
		t.Skip("no git")
	}
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "git.log")
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" >> %s\nexec %s \"$@\"\n", log, real)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "HOME=" + d.home}
	if _, err := d.addAs(d.home, nil, wire.AddTask{RunCommand: wire.RunCommand{Env: env}, Name: "z", Repos: []string{"nope"}}); err == nil {
		t.Fatal("an add of a repo nobody has succeeded")
	}
	if b, _ := os.ReadFile(log); len(b) == 0 {
		t.Error("the request's git never ran: Prepare read git with wispd's environment")
	}
}

// With nothing to add to a running task, wispd answers NoRun, with what
// wisp add says on stdout.
func TestAnAddWithNothingToRunAnswersItsLines(t *testing.T) {
	label := fmt.Sprintf("wisp-api-add-%d", os.Getpid())
	t.Setenv("WISP_TMUX_SOCKET", label)
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	socket := filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), label)
	t.Cleanup(func() {
		_ = tmux.KillServer()
		_ = os.Remove(socket) // tmux leaves its socket file behind
	})
	d := fixture(t)
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "feat-x", Window: "w", Dir: d.home, Format: "#{pane_id}"}); err != nil {
		t.Fatal(err)
	}
	got, err := d.addAs(d.home, nil, wire.AddTask{Name: "feat-x", Repos: []string{"backend"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []wire.Line{{Text: "wisp: backend is already in feat-x", Stream: wire.StreamOut}}
	if !got.NoRun || got.ID != "" || got.Attach != "" || len(got.Lines) != 1 || got.Lines[0] != want[0] {
		t.Errorf("answer %+v, want NoRun with %+v", got, want)
	}
}

// An add of a new task cut short before its records holds a lock no
// other add knows. The next add of that name meets it as Start meets a
// holder (F14): wispd resumes it, and the add is told the task is busy,
// with wispd as its owner, never the dead one. The run ends, and the add
// after that meets nothing.
func TestAnAddMeetsAnInterruptedAddOfItsNameByResumingIt(t *testing.T) {
	id := qidtest.ID[qid.Run](41)
	dead := run.Owner{PID: 999999, Started: "Thu Jan  1 00:00:00 1970"}
	d := fixture(t)
	// Stored once wispd runs, as a process that stopped after wispd
	// started would leave it: wispd resumes those it finds as it starts.
	st, err := sqlite.Open(d.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	at := now.Add(-time.Hour)
	held := run.Run{ID: id, DisplayID: id.DisplayID(), Workflow: add.Name, Version: add.Version,
		TaskID: qidtest.ID[qid.Task](41).Qid(), Task: "y", Caller: actor.Actor{Kind: actor.User}, State: run.Running,
		MakesTask: true, Owner: dead, Epoch: 1, Env: []string{"PATH=" + os.Getenv("PATH")}, StartedAt: at, UpdatedAt: at,
		Activities: []activity.Row{{Seq: 1, Name: "records", Kind: activity.Local, State: activity.Pending}}}
	if err := run.Insert(st.DB, held); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = d.addAs(d.home, nil, wire.AddTask{Name: "y", Repos: []string{"backend"}})
	var we *wire.Error
	want := fmt.Sprintf("y is busy: add run %s (pid %d)", id.DisplayID(), os.Getpid())
	if !errors.As(err, &we) || we.Code != string(errs.Conflict) || we.Message != want {
		t.Errorf("the next add = %v, want %q", err, want)
	}
	if _, _, us := d.watch(t, string(id.Qid())); func() string { s, _ := lastOf(us); return s }() == "running" {
		t.Errorf("the add cut short still runs: %+v", us)
	}
	if _, err := d.addAs(d.home, nil, wire.AddTask{Name: "y", Repos: []string{"backend"}}); err != nil && strings.Contains(err.Error(), "is busy") {
		t.Errorf("the add after it = %v, want it past the holder", err)
	}
}
