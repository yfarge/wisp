package add

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	sessionconfig "wisp/lib/domain-session/config"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Every add step checks the policy first (Decision 15): with no caller it
// does nothing and returns ErrNoCaller.
func TestEveryAddStepChecksThePolicy(t *testing.T) {
	r := newRig(t)
	s := Deps{Store: r.st, Exe: "/bin/wisp"}.steps()
	in := r.newTask("X", "backend")
	in.Repos[0].HasSetup = true
	folder := in.Folder
	ctx := context.Background()
	setupRun := qidtest.ID[qid.SetupRun](1)
	for name, step := range map[string]func() error{
		"Settings":        func() error { return s.Settings(ctx, in.TaskID, in.Folder, io.Discard) },
		"OpenSession":     func() error { return s.OpenSession(ctx, in, map[string]runs.ID{"backend": setupRun}, io.Discard) },
		"OpenRepoWindows": func() error { return s.OpenRepoWindows(ctx, in, "backend", setupRun) },
		"ResumeSession":   func() error { _, err := s.ResumeSession(ctx, in); return err },
		"OpenSetupWindow": func() error { return s.OpenSetupWindow(ctx, in, "backend", setupRun) },
		"InTx": func() error {
			return s.InTx(ctx, in.TaskID, func(tx sqlite.Tx) error { return os.MkdirAll(folder, 0o755) })
		},
	} {
		if err := step(); !errors.Is(err, check.ErrNoCaller) {
			t.Errorf("%s with no caller = %v, want ErrNoCaller", name, err)
		}
		if exists(folder) {
			t.Fatalf("%s with no caller made %s", name, folder)
		}
	}
}

// An add's Settings that can't write the task's settings file warns on
// the step's out, and the add goes on.
func TestAnAddsSettingsItCantWriteAreAWarning(t *testing.T) {
	r := newRig(t)
	folder := filepath.Join(t.TempDir(), "X")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	// .claude is a file, so no settings.json can go in it.
	if err := os.WriteFile(filepath.Join(folder, ".claude"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	ctx := actor.With(context.Background(), asUser)
	if err := (Deps{Store: r.st, Exe: "/bin/wisp"}).steps().Settings(ctx, qid.NewOf[qid.Task](time.Now()), folder, &out); err != nil {
		t.Fatalf("Settings = %v, want nil: a warning", err)
	}
	if want := "wisp: warning: writing " + filepath.Join(folder, ".claude", "settings.json") + ": "; !strings.HasPrefix(out.String(), want) {
		t.Errorf("Settings said %q, want %q...", out.String(), want)
	}
}

// An add of a task that doesn't exist yet locks the id its own plan gives
// the task, so it can't meet another add of that name cut short before
// its records. That add counts as the holder all the same: parked, it is
// the parked error; else wispd runs it, and it is busy.
func TestAnAddOfANewNameMeetsAnUnfinishedAddOfThatName(t *testing.T) {
	user := actor.Actor{Kind: actor.User}
	for _, c := range []struct {
		name  string
		state run.State
		code  errs.Code
		text  string
	}{
		{"parked", run.Parked, errs.Parked, "Y has a parked add run: wisp workflow show "},
		{"running", run.Running, errs.Conflict, "Y is busy: add run "},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			now := time.Now()
			id := qid.NewOf[qid.Run](now)
			held := run.Run{ID: id, DisplayID: id.DisplayID(), Workflow: Name, Version: Version,
				TaskID: qid.NewOf[qid.Task](now).Qid(), Task: "Y", Caller: user, State: c.state, MakesTask: true,
				Owner: self, StartedAt: now, UpdatedAt: now}
			if c.state == run.Parked {
				held.Owner, held.Reason, held.ParkedSeq = run.Owner{}, "stopped by Ctrl-C", 1
			}
			if err := run.Insert(r.st.DB, held); err != nil {
				t.Fatal(err)
			}
			// An add of another name is no holder.
			oid := qid.NewOf[qid.Run](now.Add(time.Millisecond))
			if err := run.Insert(r.st.DB, run.Run{ID: oid, DisplayID: oid.DisplayID(), Workflow: Name, Version: Version,
				TaskID: qid.NewOf[qid.Task](now).Qid(), Task: "Z", Caller: user, State: run.Parked, Reason: "x", ParkedSeq: 1,
				MakesTask: true, StartedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			err := meetAddOfName(r.st, "Y")
			if errs.CodeOf(err) != c.code || err == nil || !strings.HasPrefix(err.Error(), c.text) {
				t.Errorf("err = %v (%s), want %s starting %q", err, errs.CodeOf(err), c.code, c.text)
			}
		})
	}
	t.Run("none", func(t *testing.T) {
		if err := meetAddOfName(newRig(t).st, "Y"); err != nil {
			t.Errorf("with no add of Y: %v", err)
		}
	})
}

// windows' Do may be tried again after it opened some windows (Decision
// 5): OpenSession and OpenRepoWindows open only the windows that aren't
// open yet, so a try again opens none twice. The session is laid out as
// the config says: the agent window at the task folder, then each repo's.
func TestTheAddStepsOpenNoWindowTwice(t *testing.T) {
	tmuxServer(t)
	r := newRig(t)
	d := Deps{Store: r.st, Exe: "/bin/wisp", Config: Config{Session: sessionconfig.Section{Windows: []sessionconfig.Window{
		{Name: "claude", Command: "omp"}, {Name: "shell"},
	}}}}
	d.Config.Agent.Restore.Allow = []string{"omp"}
	real := d.steps()
	f := r.f.steps()
	f.OpenSession, f.OpenRepoWindows, f.Settings = real.OpenSession, real.OpenRepoWindows, real.Settings
	e := run.New(r.st, run.NewRegistry(workflow(f)), run.Options{Self: self, Alive: func(o run.Owner) (bool, error) { return o == self, nil },
		Scope: scope, Backoff: []time.Duration{}, Out: &r.out})
	in := r.newTask("X", "backend", "frontend")
	got, err := e.Start(actor.With(context.Background(), asUser), run.Begin{Workflow: Name, Plan: Plan(in), LockKey: string(in.TaskID),
		TaskID: in.TaskID.Qid(), Task: in.Name, Input: in, MakesTask: true})
	if err != nil {
		t.Fatal(err)
	}
	if done, err := e.Execute(context.Background(), got.ID, r.sig); err != nil || done.State != run.Completed {
		t.Fatalf("add = %v, %s; want completed", err, done.State)
	}
	before := windowsOf(t, "X")
	if want := []string{"claude", "backend:shell", "frontend:shell"}; !slices.Equal(before, want) {
		t.Errorf("X's windows = %q, want %q", before, want)
	}
	ctx := actor.With(context.Background(), asUser)
	if err := real.OpenSession(ctx, in, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := windowsOf(t, "X"); !slices.Equal(got, before) {
		t.Errorf("OpenSession again: X's windows are %q, want them as they were: %q", got, before)
	}
	in.New = false
	if err := real.OpenRepoWindows(ctx, in, "frontend", ""); err != nil {
		t.Fatal(err)
	}
	if got := windowsOf(t, "X"); !slices.Equal(got, before) {
		t.Errorf("OpenRepoWindows again: X's windows are %q, want them as they were: %q", got, before)
	}
}

// What a completed add tells its agent is the same wherever the add
// finished. It is read from the run alone (tellAdded).
func TestACompletedAddTellsItsAgentFromTheRun(t *testing.T) {
	now := time.Now()
	in := Input{TaskID: qid.NewOf[qid.Task](now), Name: "C", Folder: "/t/C", Agent: true,
		Repos: []Repo{{RepoName: "backend", Path: "/t/C/backend", WorktreeID: worktree.NewID(now)}}}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	completedRun := func(acts ...activity.Row) run.Run {
		return run.Run{Workflow: Name, State: run.Completed, Input: raw, Activities: acts}
	}
	for _, c := range []struct {
		name string
		r    run.Run
		want string
	}{
		{"set up", completedRun(activity.Row{Name: "setup:backend", State: activity.Done, Output: json.RawMessage(`{"run":"qid::setup_run:00000000-0000-7000-8000-000000000007"}`)}),
			"wisp: added C/backend\n  folder: /t/C/backend\n" +
				"  setup: running in the backend:setup window; wisp setup --wait C/backend waits for it to finish\n"},
		{"stopped before its setup window", completedRun(
			activity.Row{Name: "setup:backend", State: activity.Done, Output: json.RawMessage(`{"run":"qid::setup_run:00000000-0000-7000-8000-000000000007"}`)},
			activity.Row{Name: "setup_window:backend", State: activity.Done, Output: json.RawMessage(`{"kept":true}`)}),
			"wisp: added C/backend, but its session stopped meanwhile; the user's wisp resume C brings the task back\n"},
		{"kept stopped", completedRun(activity.Row{Name: "keep_stopped", State: activity.Done, Output: json.RawMessage(`{"archived":true}`)}),
			"wisp: added C/backend, but it was archived meanwhile, and the new worktree is archived with it; " +
				"the user's wisp resume C brings the task back\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := tellAdded(c.r, in, &out); err != nil || out.String() != c.want {
				t.Errorf("tellAdded = %v, printed\n%q\nwant nil, printed\n%q", err, out.String(), c.want)
			}
		})
	}
	// Your add tells you nothing.
	mine := in
	mine.Agent = false
	var out bytes.Buffer
	if _ = tellAdded(completedRun(), mine, &out); out.Len() != 0 {
		t.Errorf("your add printed %q, want nothing", out.String())
	}
}

// A session that stopped after the step looked for it is made again by
// the windows it opens: tagged with the task, as a new task's is.
func TestARepoWindowsSessionMadeAgainIsTaggedWithTheTask(t *testing.T) {
	tmuxServer(t)
	r := newRig(t)
	in := r.newTask("X", "backend")
	r.made(in)
	if tmux.SessionExists("X") {
		if err := tmux.KillSession("X"); err != nil {
			t.Fatal(err)
		}
	}
	in.New = false
	s := (Deps{Store: r.st, Exe: "/bin/wisp", Config: Config{Session: sessionconfig.Section{Windows: []sessionconfig.Window{{Name: "shell"}}}}}).steps()
	if err := s.OpenRepoWindows(actor.With(context.Background(), asUser), in, "backend", ""); err != nil {
		t.Fatal(err)
	}
	if got := session.Tagged(in.TaskID.Qid()); got != "X" {
		t.Errorf("the session tagged with X's task is %q, want X", got)
	}
}

// An agent's add to a task whose session stopped since the add was
// planned opens no setup window (errStoppedMeanwhile): opening one would
// start a session of a lone window. The run it began reads as died, so
// the user's resume, or wisp setup, reruns it. A session still running
// gets its setup window.
func TestAnAgentsAddOpensNoSetupWindowOnceItsSessionIsGone(t *testing.T) {
	tmuxServer(t)
	r := newRig(t)
	in := r.made(r.newTask("X", "backend"))
	in.New, in.Agent = false, true
	in.Repos[0].HasSetup = true
	rp := in.Repos[0]
	id, err := runs.Begin(r.st, &runs.Target{ID: rp.WorktreeID, TaskID: in.TaskID.Qid(), Label: "backend/X", Path: rp.Path})
	if err != nil {
		t.Fatal(err)
	}
	wisp := filepath.Join(t.TempDir(), "wisp")
	if err := os.WriteFile(wisp, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	steps := (Deps{Store: r.st, Exe: wisp}).steps()
	ctx := actor.With(context.Background(), asUser)
	if tmux.SessionExists("X") {
		if err := tmux.KillSession("X"); err != nil {
			t.Fatal(err)
		}
	}
	if err := steps.OpenSetupWindow(ctx, in, "backend", id); !errors.Is(err, errStoppedMeanwhile) {
		t.Errorf("OpenSetupWindow with the session gone = %v, want errStoppedMeanwhile", err)
	}
	if tmux.SessionExists("X") {
		t.Error("OpenSetupWindow with the session gone started X's session")
	}
	if !runs.NeedsRerun(r.st, rp.WorktreeID) {
		t.Error("the run it began doesn't need a rerun, want the next resume to rerun it")
	}

	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "X", Window: "shell", Dir: r.root}); err != nil {
		t.Fatal(err)
	}
	if err := steps.OpenSetupWindow(ctx, in, "backend", id); err != nil {
		t.Fatalf("OpenSetupWindow with the session running = %v", err)
	}
	if got := windowsOf(t, "X"); !slices.Contains(got, "backend:setup") {
		t.Errorf("X's windows are %q, want its backend:setup window", got)
	}
}
