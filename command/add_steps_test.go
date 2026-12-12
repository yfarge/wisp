package command

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-orchestration/add"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// Every add step wisp's command fills checks the policy first (Decision
// 15): with no caller it does nothing and returns ErrNoCaller.
func TestEveryAddStepChecksThePolicy(t *testing.T) {
	st, cfg := storeAndConfig(t)
	s := addSteps(st, cfg)
	now := time.Now()
	folder := filepath.Join(t.TempDir(), "X")
	in := add.Input{
		TaskID: qid.NewOf[qid.Task](now), Name: "X", Folder: folder, New: true, CreatedAt: now,
		Repos: []add.Repo{{Repo: "github.com/acme/backend", RepoName: "backend", Path: filepath.Join(folder, "backend"),
			WorktreeID: worktree.NewID(now), HasSetup: true}},
	}
	ctx := context.Background()
	for name, step := range map[string]func() error{
		"Settings":        func() error { return s.Settings(ctx, in.TaskID, in.Folder, io.Discard) },
		"OpenSession":     func() error { return s.OpenSession(ctx, in, map[string]int64{"backend": 1}) },
		"OpenRepoWindows": func() error { return s.OpenRepoWindows(ctx, in, "backend", 1) },
		"ResumeSession":   func() error { _, err := s.ResumeSession(ctx, in.TaskID); return err },
		"OpenSetupWindow": func() error { return s.OpenSetupWindow(ctx, in, "backend", 1) },
		"InTx": func() error {
			return s.InTx(ctx, in.TaskID, func(tx sqlite.Tx) error { return os.MkdirAll(folder, 0o755) })
		},
	} {
		if err := step(); !errors.Is(err, policycheck.ErrNoCaller) {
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
	st, cfg := storeAndConfig(t)
	folder := filepath.Join(t.TempDir(), "X")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	// .claude is a file, so no settings.json can go in it.
	if err := os.WriteFile(filepath.Join(folder, ".claude"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := addSteps(st, cfg).Settings(asUser, qid.NewOf[qid.Task](time.Now()), folder, &out); err != nil {
		t.Fatalf("Settings = %v, want nil: a warning", err)
	}
	if want := "wisp: warning: writing " + filepath.Join(folder, ".claude", "settings.json") + ": "; !strings.HasPrefix(out.String(), want) {
		t.Errorf("Settings said %q, want %q...", out.String(), want)
	}
}

// An add of a task that doesn't exist yet locks the id its own plan gives
// the task, so it can't meet another add of that name cut short before
// its records. That add counts as the holder all the same (preflight
// finding 24): parked, it is the parked error; live, busy; interrupted,
// it is finished first by the user or its own caller, and is a conflict
// to anyone else.
func TestAnAddOfANewNameMeetsAnUnfinishedAddOfThatName(t *testing.T) {
	me, err := self()
	if err != nil {
		t.Fatal(err)
	}
	user := actor.Actor{Kind: actor.User}
	other := actor.Actor{Kind: actor.Agent, Task: "Q", TaskID: string(qid.NewOf[qid.Task](time.Now()))}
	for _, c := range []struct {
		name     string
		state    run.State
		owner    run.Owner
		by       actor.Actor
		code     errs.Code
		text     string
		finished bool
	}{
		{name: "parked", state: run.Parked, by: user, code: errs.Parked, text: "Y has a parked add run: wisp workflow show "},
		{name: "live", state: run.Running, owner: me, by: user, code: errs.Conflict, text: "Y is busy: add run "},
		{name: "interrupted, the user", state: run.Running, by: user, finished: true},
		{name: "interrupted, another agent", state: run.Running, by: other, code: errs.Conflict,
			text: "Y has an unfinished add started by the user; ask the user"},
	} {
		t.Run(c.name, func(t *testing.T) {
			st, _ := storeAndConfig(t)
			now := time.Now()
			id := qid.NewOf[qid.Run](now)
			held := run.Run{ID: id, DisplayID: id.DisplayID(), Workflow: add.Name, Version: add.Version,
				TaskID: qid.NewOf[qid.Task](now).Qid(), Task: "Y", Caller: user, State: c.state, MakesTask: true,
				Owner: c.owner, StartedAt: now, UpdatedAt: now}
			if c.state == run.Parked {
				held.Reason, held.ParkedSeq = "stopped by Ctrl-C", 1
			}
			if err := run.Insert(st.DB, held); err != nil {
				t.Fatal(err)
			}
			// An add of another name is no holder.
			oid := qid.NewOf[qid.Run](now.Add(time.Millisecond))
			if err := run.Insert(st.DB, run.Run{ID: oid, DisplayID: oid.DisplayID(), Workflow: add.Name, Version: add.Version,
				TaskID: qid.NewOf[qid.Task](now).Qid(), Task: "Z", Caller: user, State: run.Parked, Reason: "x", ParkedSeq: 1,
				MakesTask: true, StartedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			var resumed []run.ID
			saved := resumeInChild
			resumeInChild = func(r run.Run) error { resumed = append(resumed, r.ID); return nil }
			t.Cleanup(func() { resumeInChild = saved })

			err := meetAddOfName(st, c.by, "Y")
			if c.finished {
				if err != nil || len(resumed) != 1 || resumed[0] != id {
					t.Errorf("err = %v, finished %v; want nil, having finished %s", err, resumed, id)
				}
				return
			}
			if errs.CodeOf(err) != c.code || err == nil || !strings.HasPrefix(err.Error(), c.text) {
				t.Errorf("err = %v (%s), want %s starting %q", err, errs.CodeOf(err), c.code, c.text)
			}
			if len(resumed) != 0 {
				t.Errorf("it finished %v, want nothing finished", resumed)
			}
		})
	}
	t.Run("none", func(t *testing.T) {
		st, _ := storeAndConfig(t)
		if err := meetAddOfName(st, user, "Y"); err != nil {
			t.Errorf("with no add of Y: %v", err)
		}
	})
}

// windows' Do may be tried again after it opened some windows (Decision
// 5): OpenSession and OpenRepoWindows open only the windows that aren't
// open yet, so a try again opens none twice.
func TestTheAddStepsOpenNoWindowTwice(t *testing.T) {
	s := newSandbox(t, "")
	for k, v := range map[string]string{"WISP_TMUX_SOCKET": s.sock, "HOME": s.home, "XDG_STATE_HOME": s.path("state"),
		"CLAUDE_CONFIG_DIR": ""} {
		t.Setenv(k, v)
	}
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "X", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	before := s.tmux("list-windows", "-t", "=X:", "-F", "#{window_name}")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	st, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	x, err := findTask(st, "X")
	if err != nil || x == nil {
		t.Fatalf("task X: %v, %v", x, err)
	}
	members, err := task.Members(st, x.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := add.Input{TaskID: x.ID, Name: "X", Folder: x.Folder, New: true}
	for _, m := range members {
		in.Repos = append(in.Repos, add.Repo{Repo: m.Repo, RepoName: m.RepoName, Path: m.Path, WorktreeID: m.ID})
	}
	steps, ctx := addSteps(st, cfg), actor.With(context.Background(), actor.Actor{Kind: actor.User})

	if err := steps.OpenSession(ctx, in, nil); err != nil {
		t.Fatal(err)
	}
	if got := s.tmux("list-windows", "-t", "=X:", "-F", "#{window_name}"); got != before {
		t.Errorf("OpenSession again: X's windows are\n%s\nwant them as they were:\n%s", got, before)
	}
	in.New = false
	if err := steps.OpenRepoWindows(ctx, in, "frontend", 0); err != nil {
		t.Fatal(err)
	}
	if got := s.tmux("list-windows", "-t", "=X:", "-F", "#{window_name}"); got != before {
		t.Errorf("OpenRepoWindows again: X's windows are\n%s\nwant them as they were:\n%s", got, before)
	}
}

// What a completed add tells its agent is the same wherever the add
// finished: in wisp add, or in another command that finished it after it
// was cut short (RunRunner). It is read from the run alone (tellAdded).
func TestACompletedAddTellsItsAgentFromTheRun(t *testing.T) {
	now := time.Now()
	in := add.Input{TaskID: qid.NewOf[qid.Task](now), Name: "C", Folder: "/t/C", Agent: true,
		Repos: []add.Repo{{RepoName: "backend", Path: "/t/C/backend", WorktreeID: worktree.NewID(now)}}}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	completed := func(acts ...activity.Row) run.Run {
		return run.Run{Workflow: add.Name, State: run.Completed, Input: raw, Activities: acts}
	}
	for _, c := range []struct {
		name string
		r    run.Run
		kept bool
		want string
	}{
		{"set up", completed(activity.Row{Name: "setup:backend", State: activity.Done, Output: json.RawMessage(`{"run":7}`)}), false,
			"wisp: added C/backend\n  folder: /t/C/backend\n" +
				"  setup: running in the backend:setup window; wisp setup --wait C/backend waits for it to finish\n"},
		{"kept stopped", completed(activity.Row{Name: "keep_stopped", State: activity.Done, Output: json.RawMessage(`{"archived":true}`)}), true,
			"wisp: added C/backend, but it was archived meanwhile, and the new worktree is archived with it; " +
				"the user's wisp resume C brings the task back\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var kept bool
			var err error
			out := stdoutOf(t, func() { kept, err = tellAdded(c.r) })
			if err != nil || kept != c.kept || out != c.want {
				t.Errorf("tellAdded = %v, %v, printed\n%q\nwant %v, nil, printed\n%q", kept, err, out, c.kept, c.want)
			}
		})
	}
	// Your add tells you nothing.
	in.Agent = false
	raw, _ = json.Marshal(in)
	r := completed()
	r.Input = raw
	if out := stdoutOf(t, func() { _, _ = tellAdded(r) }); out != "" {
		t.Errorf("your add printed %q, want nothing", out)
	}
}
