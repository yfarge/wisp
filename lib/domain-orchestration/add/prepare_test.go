package add

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/run"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/gateway/git/gittest"
)

func TestBriefOutcome(t *testing.T) {
	for in, want := range map[string]string{
		"# Title\nbody": "Title", "\n  \n### A  b\n": "A b", "plain": "plain", "": "", "#\n#  \nx": "x",
	} {
		if got := BriefOutcome(in); got != want {
			t.Errorf("BriefOutcome(%q) = %q, want %q", in, got, want)
		}
	}
}

// prepareCfg is the config Prepare reads in these tests: tasks in the
// rig's tasks folder.
func (r *rig) prepareCfg() Config {
	return Config{Task: taskconfig.Section{TasksDir: filepath.Join(r.root, "tasks")}}
}

// --repos with no name joins the task the caller's folder is in; outside
// a task it still needs a name.
func TestPrepareJoinsTheTaskTheFolderIsIn(t *testing.T) {
	r := newRig(t)
	x := r.made(r.newTask("X", "backend"))
	ctx := actor.With(context.Background(), asUser)
	p, err := Prepare(ctx, r.st, r.prepareCfg(), Request{Repos: []string{"frontend"}}, x.Folder)
	if err != nil {
		t.Fatal(err)
	}
	in, ok := p.Begin.Input.(Input)
	if !ok || p.Begin.Task != "X" || in.New || in.TaskID != x.TaskID || len(in.Repos) != 1 || in.Repos[0].RepoName != "frontend" {
		t.Errorf("Prepare = %+v, want frontend joining X", p.Begin)
	}
	if p.Attach != "X" {
		t.Errorf("Attach = %q, want X: your add attaches", p.Attach)
	}
	_, err = Prepare(ctx, r.st, r.prepareCfg(), Request{Repos: []string{"frontend"}}, r.root)
	if errs.CodeOf(err) != errs.Usage || err.Error() != Usage {
		t.Errorf("outside a task = %v, want the usage line", err)
	}
}

// An add that names no repos takes the repo of the folder it was made in,
// as wisp add did: from <root>/acme/backend it plans backend. From a
// folder in no repo it is refused with the line wisp add said, and that
// comes before the name's check: no repos and the name a b there is the
// repo's error too. Neither refusal says a line first.
func TestAddWithNoReposTakesTheRepoOfTheCallersFolder(t *testing.T) {
	r := newRig(t)
	backend := filepath.Join(r.root, "acme", "backend")
	gittest.Run(t, r.root, "init", "-q", "-b", "main", backend)
	gittest.Run(t, backend, "commit", "-q", "--allow-empty", "-m", "first")
	backend, err := filepath.EvalSymlinks(backend) // as git names it
	if err != nil {
		t.Fatal(err)
	}
	ctx := actor.With(context.Background(), asUser)

	p, err := Prepare(ctx, r.st, r.prepareCfg(), Request{Name: "feat-x"}, backend)
	if err != nil {
		t.Fatal(err)
	}
	if in, ok := p.Begin.Input.(Input); !ok || len(in.Repos) != 1 || in.Repos[0].RepoName != "backend" || in.Repos[0].Dir != backend {
		t.Errorf("Prepare from %s planned %+v, want backend", backend, p.Begin.Input)
	}

	nowhere := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(nowhere)) // no repo around the temp folder is found
	const want = "wisp add must be run from within a git repository, or name repos with --repos"
	for _, name := range []string{"feat-x", "a b"} {
		p, err := Prepare(ctx, r.st, r.prepareCfg(), Request{Name: name}, nowhere)
		if errs.CodeOf(err) != errs.Usage || err == nil || err.Error() != want {
			t.Errorf("%s from a folder in no repo = %v, want usage %q", name, err, want)
		}
		if len(p.Lines) != 0 {
			t.Errorf("%s from a folder in no repo said %+v first, want nothing", name, p.Lines)
		}
	}
}

// A brief, even an empty file, is only for a new task.
func TestPrepareRefusesABriefForAnExistingTask(t *testing.T) {
	r := newRig(t)
	x := r.made(r.newTask("X", "backend"))
	_, err := Prepare(actor.With(context.Background(), asUser), r.st, r.prepareCfg(),
		Request{Name: "X", Repos: []string{"frontend"}, BriefGiven: true}, x.Folder)
	if errs.CodeOf(err) != errs.Usage || err.Error() != "--brief is only for a new task" {
		t.Errorf("Prepare = %v, want --brief is only for a new task", err)
	}
}

// An agent's add, or one with --no-attach, never takes over your screen.
func TestPrepareAttachesOnlyYourAdd(t *testing.T) {
	r := newRig(t)
	x := r.made(r.newTask("X", "backend"))
	lead := actor.Actor{Kind: actor.Agent, Task: "X", TaskID: string(x.TaskID)}
	for _, c := range []struct {
		name string
		by   actor.Actor
		req  Request
		want string
	}{
		{"yours", asUser, Request{Name: "Y", Repos: []string{"backend"}}, "Y"},
		{"--no-attach", asUser, Request{Name: "Y", Repos: []string{"backend"}, NoAttach: true}, ""},
		{"an agent's", lead, Request{Name: "Y", Repos: []string{"backend"}}, ""},
	} {
		p, err := Prepare(actor.With(context.Background(), c.by), r.st, r.prepareCfg(), c.req, r.repos["backend"])
		if err != nil || p.Attach != c.want {
			t.Errorf("%s: Attach = %q, %v; want %q", c.name, p.Attach, err, c.want)
		}
	}
}

// An unfinished add of a new task of the same name is met here, as its
// lock is another task id: parked, it is the parked error; else it is
// the busy holder, which wispd meets (runner.Meet): one interrupted, it
// resumes.
func TestPrepareMeetsAnUnfinishedAddOfTheName(t *testing.T) {
	for _, state := range []run.State{run.Parked, run.Running} {
		r := newRig(t)
		now := time.Now()
		id := qid.NewOf[qid.Run](now)
		held := run.Run{ID: id, DisplayID: id.DisplayID(), Workflow: Name, Version: Version, TaskID: qid.NewOf[qid.Task](now).Qid(),
			Task: "Y", Caller: asUser, State: state, MakesTask: true, Owner: run.Owner{PID: 1, Started: "gone"}, StartedAt: now, UpdatedAt: now}
		if state == run.Parked {
			held.Owner, held.Reason, held.ParkedSeq = run.Owner{}, "x", 1
		}
		if err := run.Insert(r.st.DB, held); err != nil {
			t.Fatal(err)
		}
		_, err := Prepare(actor.With(context.Background(), asUser), r.st, r.prepareCfg(), Request{Name: "Y", Repos: []string{"backend"}}, r.root)
		var parked *run.ParkedError
		var busy *run.BusyError
		switch {
		case state == run.Parked && (!errors.As(err, &parked) || !parked.Held || parked.Run.ID != id):
			t.Errorf("parked: %v, want the parked holder", err)
		case state == run.Running && (!errors.As(err, &busy) || busy.Holder.ID != id):
			t.Errorf("interrupted: %v, want the holder, to meet", err)
		}
	}
}

// Two adds of one new name at once: when the other add records the task
// after this one looked for it and found none, but before it reads the
// repo's record, the record is in the task now. The add plans again, to
// join the task the other add made, not a new task with no repos, whose
// records step could only fail.
func TestPrepareJoinsATaskAnotherAddMadeMeanwhile(t *testing.T) {
	r := newRig(t)
	var winner Input
	lookedForTask = func() {
		lookedForTask = func() {}
		winner = r.made(r.newTask("Y", "backend"))
	}
	t.Cleanup(func() { lookedForTask = func() {} })
	p, err := Prepare(actor.With(context.Background(), asUser), r.st, r.prepareCfg(),
		Request{Name: "Y", Repos: []string{"backend"}, NoAttach: true}, r.repos["backend"])
	if err != nil {
		t.Fatal(err)
	}
	in, ok := p.Begin.Input.(Input)
	if !ok || in.New || in.TaskID != winner.TaskID || in.Checked != winner.TaskID || len(in.Repos) != 0 || p.Begin.MakesTask {
		t.Errorf("Prepare planned New %v, task %s, checked %q, %d repos, makes task %v; want no repos joining the task the other add made, %s",
			in.New, in.TaskID, in.Checked, len(in.Repos), p.Begin.MakesTask, winner.TaskID)
	}
	if len(p.Lines) != 1 || p.Lines[0].Text != "wisp: backend is already in Y" {
		t.Errorf("Lines = %+v, want backend is already in Y", p.Lines)
	}
}

// An add whose plan to join the task another add made meanwhile would be
// refused, where its request was fine for a new task, isn't planned
// again: it gets the conflict, and runs wisp add again. A brief is only
// for a new task; an agent's scope may not take the other add's task.
func TestPrepareDoesntJoinATaskMadeMeanwhileItCouldntAskFor(t *testing.T) {
	const want = "task 'Y' was made or replaced meanwhile; run wisp add again"
	for _, c := range []struct {
		name string
		lead bool
		req  Request
	}{
		{"a brief", false, Request{Name: "Y", Repos: []string{"backend"}, Brief: "# Plan\n", BriefGiven: true}},
		{"an agent's add", true, Request{Name: "Y", Repos: []string{"backend"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			by := asUser
			if c.lead {
				x := r.made(r.newTask("X", "frontend"))
				by = actor.Actor{Kind: actor.Agent, Task: "X", TaskID: string(x.TaskID)}
			}
			lookedForTask = func() {
				lookedForTask = func() {}
				r.made(r.newTask("Y", "backend")) // your add, outside the agent's scope
			}
			t.Cleanup(func() { lookedForTask = func() {} })
			_, err := Prepare(actor.With(context.Background(), by), r.st, r.prepareCfg(), c.req, r.repos["backend"])
			if errs.CodeOf(err) != errs.Conflict || err.Error() != want {
				t.Errorf("Prepare = %v (%s), want the conflict %q", err, errs.CodeOf(err), want)
			}
		})
	}
}
