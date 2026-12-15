package command

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// wfNow is the fixed now the run tables are drawn at.
var wfNow = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

// wireRunOf is a run as wispd sends it: workflow on task, in state,
// started ago before wfNow, at the activity at, with activities named and
// in the states given.
func wireRunOf(display, workflow, task, state string, ago time.Duration, at string, acts ...string) wire.Run {
	r := wire.Run{DisplayID: display, Workflow: workflow, Version: 1, Task: task, State: state, At: at,
		Caller: wire.Caller{Kind: actor.User}, StartedAt: wfNow.Add(-ago), UpdatedAt: wfNow.Add(-ago),
		Activities: []wire.Activity{}}
	for i := 0; i+1 < len(acts); i += 2 {
		r.Activities = append(r.Activities, wire.Activity{Seq: i/2 + 1, Name: acts[i], State: acts[i+1], Attempts: 1})
	}
	return r
}

// list's table: a row per run, its state as wispd says it (a running run
// with no live owner is interrupted), the activity it is at, when it
// started, and who started it.
func TestListShowsUnfinishedRunsAndAllShowsEnded(t *testing.T) {
	running := wireRunOf("aaaa1111", "add", "P", "running", 5*time.Minute, "checkout:backend",
		"records", "done", "checkout:backend", "started", "windows", "pending")
	running.OwnerPID = 100
	cutShort := wireRunOf("bbbb2222", "remove", "Q", "interrupted", 3*time.Hour, "forget", "trash", "done", "forget", "pending")
	cutShort.OwnerPID = 200
	cutShort.Caller = wire.Caller{Kind: actor.Agent, Task: "Q", TaskID: "qid::task:q"}
	parked := wireRunOf("cccc3333", "add", "R", "parked", 3*24*time.Hour, "records",
		"records", "done", "checkout:backend", "undone", "windows", "pending")
	parked.Caller = wire.Caller{Kind: actor.Agent}
	undoing := wireRunOf("dddd4444", "add", "S", "undoing", 30*time.Second, "records",
		"records", "done", "checkout:backend", "undone")
	undoing.OwnerPID = 100
	ended := wireRunOf("eeee5555", "archive", "T", "completed", 40*time.Minute, "", "stop", "done")
	ended.EndedAt = wfNow

	var out bytes.Buffer
	printRuns(&out, []wire.Run{running, cutShort, parked, undoing}, wfNow)
	want := "" +
		"RUN       WORKFLOW  TASK  STATE        AT                STARTED   BY\n" +
		"aaaa1111  add       P     running      checkout:backend  5m ago    you\n" +
		"bbbb2222  remove    Q     interrupted  forget            3h ago    agent (Q)\n" +
		"cccc3333  add       R     parked       records           3d ago    agent\n" +
		"dddd4444  add       S     undoing      records           just now  you\n"
	if out.String() != want {
		t.Errorf("list:\n%s\nwant:\n%s", out.String(), want)
	}

	out.Reset()
	printRuns(&out, []wire.Run{ended}, wfNow)
	want = "" +
		"RUN       WORKFLOW  TASK  STATE      AT  STARTED  BY\n" +
		"eeee5555  archive   T     completed  -   40m ago  you\n"
	if out.String() != want {
		t.Errorf("list --all:\n%s\nwant:\n%s", out.String(), want)
	}

	out.Reset()
	printRuns(&out, nil, wfNow)
	if want := "No unfinished runs.\n"; out.String() != want {
		t.Errorf("no runs: %q, want %q", out.String(), want)
	}
}

// show: the run's header, then a line per activity with its tries past
// the first and its error.
func TestShowListsEachActivity(t *testing.T) {
	r := wireRunOf("cccc3333", "add", "R", "parked", 3*time.Hour, "checkout:backend",
		"records", "done", "checkout:backend", "done", "windows", "failed")
	r.Reason = "undoing checkout:backend would lose work: it has changes"
	r.Caller = wire.Caller{Kind: actor.Agent, Task: "R", TaskID: "qid::task:r"}
	r.Activities[1].Attempts = 3
	r.Activities[2].Error = "no such window"
	started := r.StartedAt.Local().Format("Jan 2 15:04")

	var out bytes.Buffer
	printRun(&out, r, wfNow)
	want := "" +
		"run       cccc3333\n" +
		"workflow  add v1\n" +
		"task      R\n" +
		"state     parked\n" +
		"reason    undoing checkout:backend would lose work: it has changes\n" +
		"at        checkout:backend\n" +
		"started   " + started + " (3h ago)\n" +
		"by        agent (R)\n" +
		"\n" +
		"1. records           done\n" +
		"2. checkout:backend  done    3 tries\n" +
		"3. windows           failed  no such window\n"
	if out.String() != want {
		t.Errorf("show:\n%s\nwant:\n%s", out.String(), want)
	}

	// A run another live process runs says which; one whose owner has
	// gone is interrupted, with no pid; an ended one, when it ended and
	// why it failed.
	r = wireRunOf("aaaa1111", "remove", "P", "running", 5*time.Minute, "trash", "trash", "started")
	r.OwnerPID = 100
	out.Reset()
	printRun(&out, r, wfNow)
	if !strings.Contains(out.String(), "state     running (pid 100)\n") || !strings.Contains(out.String(), "at        trash\n") {
		t.Errorf("show of a running run:\n%s", out.String())
	}
	r.State = "interrupted"
	out.Reset()
	printRun(&out, r, wfNow)
	if !strings.Contains(out.String(), "state     interrupted\n") || !strings.Contains(out.String(), "at        trash\n") {
		t.Errorf("show of an interrupted run:\n%s", out.String())
	}
	r.State, r.OwnerPID, r.At, r.Error, r.EndedAt = "failed", 0, "", "abandoned", wfNow.Add(-time.Minute)
	out.Reset()
	printRun(&out, r, wfNow)
	ended := r.EndedAt.Local().Format("Jan 2 15:04")
	for _, line := range []string{"state     failed\n", "error     abandoned\n", "ended     " + ended + " (1m ago)\n"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("show of an ended run lacks %q:\n%s", line, out.String())
		}
	}
	if strings.Contains(out.String(), "\nat ") {
		t.Errorf("show of an ended run names an activity it is at:\n%s", out.String())
	}
}

// stepsRun stores a test/steps run of the user's on task K, in an
// isolated state whose wispd (a test build's) runs test/steps: its pivot
// step3, its first done steps done and the rest pending, in state. It
// gives the run.
func stepsRun(t *testing.T, state run.State, done int) run.Run {
	t.Helper()
	w := isolatedWispd(t)
	now := time.Now()
	id := qid.NewOf[qid.Run](now)
	r := run.Run{ID: id, DisplayID: id.DisplayID(), Workflow: "test/steps", Version: 1, TaskID: "test:K", Task: "K",
		Caller: actor.Actor{Kind: actor.User}, Env: []string{}, State: state, Pivot: 3, StartedAt: now, UpdatedAt: now}
	if state == run.Parked {
		r.Reason, r.ParkedSeq = "stopped by Ctrl-C", done+1
	}
	if state == run.Completed {
		r.EndedAt = now
	}
	dir := t.TempDir()
	for i, name := range []string{"step1", "step2", "step3", "step4"} {
		args, err := json.Marshal(map[string]string{"file": filepath.Join(dir, name)})
		if err != nil {
			t.Fatal(err)
		}
		a := activity.Row{Seq: i + 1, Name: name, Kind: activity.Checked, Args: args, State: activity.Pending}
		if i < done {
			a.State, a.Attempts, a.StartedAt, a.FinishedAt = activity.Done, 1, now, now
		}
		r.Activities = append(r.Activities, a)
	}
	st, err := sqlite.OpenCurrent(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := run.Insert(st.DB, r); err != nil {
		t.Fatal(err)
	}
	return r
}

// stateOf reads the run's state through wispd.
func stateOf(t *testing.T, id run.ID) string {
	t.Helper()
	c, err := daemon(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Run(context.Background(), client.ReadBudget, string(id.Qid()))
	if err != nil {
		t.Fatal(err)
	}
	return r.State
}

func TestResumeAndCancelOfAnEndedRunAreConflicts(t *testing.T) {
	r := stepsRun(t, run.Completed, 4)
	want := "run " + r.DisplayID + " has ended (completed)"
	for _, args := range [][]string{
		{"resume", r.DisplayID}, {"cancel", r.DisplayID}, {"cancel", "--abandon", string(r.ID)},
	} {
		codeErr(t, RunWorkflow(args), errs.Conflict, want)
	}
}

// Cancel past the pivot can't undo the run: wispd says how to finish it,
// or to leave it as it is. --abandon then ends it, undoing nothing.
func TestCancelPastThePivotSaysHowToFinish(t *testing.T) {
	r := stepsRun(t, run.Parked, 3)
	id := r.DisplayID
	codeErr(t, RunWorkflow([]string{"cancel", id}), errs.Conflict, "run "+id+" is past the point of no return: "+
		"wisp workflow resume "+id+" finishes it, or wisp workflow cancel --abandon "+id+" leaves it as it is")
	if got := stateOf(t, r.ID); got != "parked" {
		t.Fatalf("the run is %s, want it parked still", got)
	}

	var err error
	out := stdoutOf(t, func() { err = RunWorkflow([]string{"cancel", "--abandon", id}) })
	if err != nil {
		t.Fatalf("cancel --abandon = %v", err)
	}
	if got := stateOf(t, r.ID); got != "failed" {
		t.Errorf("abandoned, the run is %s, want failed", got)
	}
	for _, line := range []string{"state     failed\n", "error     abandoned\n", "3. step3  done\n", "4. step4  pending"} {
		if !strings.Contains(out, line) {
			t.Errorf("cancel --abandon printed no %q:\n%s", line, out)
		}
	}
}

// A run parked before its pivot is undone by cancel, in wispd, which
// then shows it.
func TestCancelUndoesAParkedRunBeforeItsPivot(t *testing.T) {
	r := stepsRun(t, run.Parked, 1)
	var err error
	out := stdoutOf(t, func() { err = RunWorkflow([]string{"cancel", r.DisplayID}) })
	if err != nil {
		t.Fatalf("cancel = %v", err)
	}
	if got := stateOf(t, r.ID); got != "cancelled" {
		t.Errorf("the run is %s, want cancelled", got)
	}
	if !strings.Contains(out, "state     cancelled\n") {
		t.Errorf("cancel printed:\n%s", out)
	}
	codeErr(t, RunWorkflow([]string{"cancel", "--abandon", r.DisplayID}), errs.Conflict, "run "+r.DisplayID+" has ended (cancelled)")
}

// Before its pivot, a run parked going forward can't be abandoned: cancel
// undoes it. Once its undo parks, as when a probe can't tell what an
// activity left, --abandon ends it, undoing and deleting nothing.
func TestAbandonEndsARunParkedInItsUndo(t *testing.T) {
	r := stepsRun(t, run.Parked, 1)
	id := r.DisplayID
	codeErr(t, RunWorkflow([]string{"cancel", "--abandon", id}), errs.Conflict, "run "+id+" hasn't passed its point of no return "+
		"and isn't parked in its undo: wisp workflow cancel "+id+" undoes it")

	p, err := client.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.OpenCurrent(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB.Exec("UPDATE workflow_run SET undo = 1, reason = 'couldn''t tell whether step1 happened' WHERE id = ?", string(r.ID)); err != nil {
		t.Fatal(err)
	}
	out := stdoutOf(t, func() { err = RunWorkflow([]string{"cancel", "--abandon", id}) })
	if err != nil {
		t.Fatalf("cancel --abandon = %v", err)
	}
	if got := stateOf(t, r.ID); got != "failed" {
		t.Errorf("abandoned, the run is %s, want failed", got)
	}
	if !strings.Contains(out, "error     abandoned\n") {
		t.Errorf("cancel --abandon printed:\n%s", out)
	}
}

func TestWorkflowUsage(t *testing.T) {
	isolatedState(t)
	for _, args := range [][]string{nil, {"bogus"}, {"list", "x"}, {"show"}, {"resume", "a", "b"}, {"cancel"}, {"show", "--all", "x"}} {
		usageErr(t, RunWorkflow(args), workflowUsage)
	}
	codeErr(t, RunWorkflow([]string{"show", "nosuch"}), errs.NotFound, "no workflow run nosuch")
}

// A run asked to cancel that stopped before it ended says what became of
// it: one cut short while undone finishes the undo when cancelled.
func TestCancelOutcome(t *testing.T) {
	// Cut short in its undo before it undid an activity: what it was
	// doing comes from the run, not its activities.
	undone := wireRunOf("aaaa1111", "add", "P", "interrupted", time.Minute, "records", "records", "done", "windows", "done")
	undone.Undoing = true
	for _, c := range []struct {
		r    wire.Run
		want string
	}{
		{wireRunOf("aaaa1111", "add", "P", "cancelled", time.Minute, ""), ""},
		{wireRunOf("aaaa1111", "add", "P", "interrupted", time.Minute, "windows", "records", "done", "windows", "started"),
			"run aaaa1111 was cut short before it was cancelled: wisp workflow cancel aaaa1111 cancels it"},
		{undone, "run aaaa1111 was cut short while it was undone: wisp workflow cancel aaaa1111 finishes the undo"},
		{wireRunOf("aaaa1111", "add", "P", "completed", time.Minute, ""), "run aaaa1111 wasn't cancelled: it ended completed"},
	} {
		err := cancelOutcome(c.r)
		if got := fmt.Sprint(err); (c.want == "" && err != nil) || (c.want != "" && got != c.want) {
			t.Errorf("%s: cancelOutcome = %v, want %q", c.r.State, err, c.want)
		}
	}
	parked := wireRunOf("aaaa1111", "add", "P", "parked", time.Minute, "windows", "records", "done", "windows", "failed")
	parked.Reason = "the window is gone"
	if err := cancelOutcome(parked); errs.CodeOf(err) != errs.Parked ||
		err.Error() != "P: add parked at windows: the window is gone; wisp workflow show aaaa1111" {
		t.Errorf("parked: cancelOutcome = %v, want the park", err)
	}
}
