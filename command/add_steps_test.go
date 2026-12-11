package command

import (
	"context"
	"errors"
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
	"wisp/lib/domain-platform-workflow/run"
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
		"Settings":        func() error { return s.Settings(ctx, in.TaskID, in.Folder) },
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
