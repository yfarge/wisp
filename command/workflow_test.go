package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
)

// wfNow is the fixed now the run tables are drawn at.
var wfNow = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

// live is the owner the tables' alive says still runs.
var live = run.Owner{PID: 100, Started: "Fri Dec 11 09:00:00 2026"}

func aliveIfLive(o run.Owner) bool { return o == live }

// builtRun is a run of workflow on task, in state, started ago before
// wfNow, with activities named and in the states given.
func builtRun(display, workflow, task string, state run.State, ago time.Duration, acts ...string) run.Run {
	r := run.Run{DisplayID: display, Workflow: workflow, Version: 1, Task: task, State: state,
		Caller: actor.Actor{Kind: actor.User}, StartedAt: wfNow.Add(-ago), UpdatedAt: wfNow.Add(-ago)}
	for i := 0; i+1 < len(acts); i += 2 {
		r.Activities = append(r.Activities, activity.Row{Seq: i/2 + 1, Name: acts[i], State: activity.State(acts[i+1]), Attempts: 1})
	}
	return r
}

// list's table: a row per run, its state as the user sees it (a running
// run with no live owner is interrupted), the activity it is at, when it
// started, and who started it.
func TestListShowsUnfinishedRunsAndAllShowsEnded(t *testing.T) {
	running := builtRun("aaaa1111", "add", "P", run.Running, 5*time.Minute,
		"records", "done", "checkout:backend", "started", "windows", "pending")
	running.Owner = live
	cutShort := builtRun("bbbb2222", "remove", "Q", run.Running, 3*time.Hour, "trash", "done", "forget", "pending")
	cutShort.Owner = run.Owner{PID: 200, Started: "Fri Dec 11 07:00:00 2026"}
	cutShort.Caller = actor.Actor{Kind: actor.Agent, Task: "Q", TaskID: "qid::task:q"}
	// Its undo of records found a change: [done, undone, pending] parks at
	// records, not windows.
	parked := builtRun("cccc3333", "add", "R", run.Parked, 3*24*time.Hour,
		"records", "done", "checkout:backend", "undone", "windows", "pending")
	parked.ParkedSeq = 1
	parked.Caller = actor.Actor{Kind: actor.Agent}
	undoing := builtRun("dddd4444", "add", "S", run.Undoing, 30*time.Second,
		"records", "done", "checkout:backend", "undone")
	undoing.Owner = live
	ended := builtRun("eeee5555", "archive", "T", run.Completed, 40*time.Minute, "stop", "done")
	ended.EndedAt = wfNow

	var out bytes.Buffer
	printRuns(&out, []run.Run{running, cutShort, parked, undoing}, wfNow, aliveIfLive)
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
	printRuns(&out, []run.Run{ended}, wfNow, aliveIfLive)
	want = "" +
		"RUN       WORKFLOW  TASK  STATE      AT  STARTED  BY\n" +
		"eeee5555  archive   T     completed  -   40m ago  you\n"
	if out.String() != want {
		t.Errorf("list --all:\n%s\nwant:\n%s", out.String(), want)
	}

	out.Reset()
	printRuns(&out, nil, wfNow, aliveIfLive)
	if want := "No unfinished runs.\n"; out.String() != want {
		t.Errorf("no runs: %q, want %q", out.String(), want)
	}
}

// show: the run's header, then a line per activity with its tries past
// the first and its error.
func TestShowListsEachActivity(t *testing.T) {
	r := builtRun("cccc3333", "add", "R", run.Parked, 3*time.Hour,
		"records", "done", "checkout:backend", "done", "windows", "failed")
	r.ParkedSeq = 2
	r.Reason = "undoing checkout:backend would lose work: it has changes"
	r.Caller = actor.Actor{Kind: actor.Agent, Task: "R", TaskID: "qid::task:r"}
	r.Activities[1].Attempts = 3
	r.Activities[2].Error = "no such window"
	started := r.StartedAt.Local().Format("Jan 2 15:04")

	var out bytes.Buffer
	printRun(&out, r, wfNow, aliveIfLive)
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

	// A run another live process runs says which; an ended one, when it
	// ended and why it failed.
	r = builtRun("aaaa1111", "remove", "P", run.Running, 5*time.Minute, "trash", "started")
	r.Owner = live
	out.Reset()
	printRun(&out, r, wfNow, aliveIfLive)
	if !strings.Contains(out.String(), "state     running (pid 100)\n") || !strings.Contains(out.String(), "at        trash\n") {
		t.Errorf("show of a running run:\n%s", out.String())
	}
	r.State, r.Owner, r.Error, r.EndedAt = run.Failed, run.Owner{}, "abandoned", wfNow.Add(-time.Minute)
	out.Reset()
	printRun(&out, r, wfNow, aliveIfLive)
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

// parkedTwo is test/two on K, parked at b, past its pivot a.
func parkedTwo(t *testing.T) run.Run {
	t.Helper()
	withWorkflow(t, twoSteps(true))
	st, cfg := storeAndConfig(t)
	r, err := startTwo(st, cfg, actor.Actor{Kind: actor.User})
	if err != nil {
		t.Fatal(err)
	}
	e, err := newEngine(st, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	var parked *run.ParkedError
	if _, err := e.Execute(context.Background(), r.ID, nil); !errors.As(err, &parked) {
		t.Fatalf("Execute = %v, want it parked", err)
	}
	return r
}

// stateOf reads the run's state from the store.
func stateOf(t *testing.T, id run.ID) run.State {
	t.Helper()
	st, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := run.Get(st.DB, id)
	if err != nil {
		t.Fatal(err)
	}
	return r.State
}

func TestResumeAndCancelOfAnEndedRunAreConflicts(t *testing.T) {
	withWorkflow(t, twoSteps(false))
	st, cfg := storeAndConfig(t)
	r, err := startTwo(st, cfg, actor.Actor{Kind: actor.User})
	if err != nil {
		t.Fatal(err)
	}
	e, err := newEngine(st, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Execute(context.Background(), r.ID, nil); err != nil {
		t.Fatal(err)
	}
	want := "run " + r.DisplayID + " has ended (completed)"
	for _, args := range [][]string{
		{"resume", r.DisplayID}, {"cancel", r.DisplayID}, {"cancel", "--abandon", string(r.ID)},
	} {
		codeErr(t, RunWorkflow(args), errs.Conflict, want)
	}
}

// Cancel past the pivot can't undo the run: it says how to finish it, or
// to leave it as it is. --abandon then ends it, undoing nothing.
func TestCancelPastThePivotSaysHowToFinish(t *testing.T) {
	r := parkedTwo(t)
	id := r.DisplayID
	codeErr(t, RunWorkflow([]string{"cancel", id}), errs.Conflict, "run "+id+" is past the point of no return: "+
		"wisp workflow resume "+id+" finishes it, or wisp workflow cancel --abandon "+id+" leaves it as it is")
	if got := stateOf(t, r.ID); got != run.Parked {
		t.Fatalf("the run is %s, want it parked still", got)
	}

	var err error
	out := stdoutOf(t, func() { err = RunWorkflow([]string{"cancel", "--abandon", id}) })
	if err != nil {
		t.Fatalf("cancel --abandon = %v", err)
	}
	if got := stateOf(t, r.ID); got != run.Failed {
		t.Errorf("abandoned, the run is %s, want failed", got)
	}
	for _, line := range []string{"state     failed\n", "error     abandoned\n", "1. a  done\n", "2. b  failed"} {
		if !strings.Contains(out, line) {
			t.Errorf("cancel --abandon printed no %q:\n%s", line, out)
		}
	}
}

// A run parked before its pivot is undone by cancel, which then shows it.
func TestCancelUndoesAParkedRunBeforeItsPivot(t *testing.T) {
	withWorkflow(t, twoSteps(false))
	st, cfg := storeAndConfig(t)
	r, err := startTwo(st, cfg, actor.Actor{Kind: actor.User})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("UPDATE workflow_run SET state = 'parked', reason = 'stopped by Ctrl-C' WHERE id = ?", string(r.ID)); err != nil {
		t.Fatal(err)
	}
	out := stdoutOf(t, func() { err = RunWorkflow([]string{"cancel", r.DisplayID}) })
	if err != nil {
		t.Fatalf("cancel = %v", err)
	}
	if got := stateOf(t, r.ID); got != run.Cancelled {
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
	withWorkflow(t, twoSteps(false))
	st, cfg := storeAndConfig(t)
	r, err := startTwo(st, cfg, actor.Actor{Kind: actor.User})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("UPDATE workflow_run SET state = 'parked', reason = 'stopped by Ctrl-C' WHERE id = ?", string(r.ID)); err != nil {
		t.Fatal(err)
	}
	id := r.DisplayID
	codeErr(t, RunWorkflow([]string{"cancel", "--abandon", id}), errs.Conflict, "run "+id+" hasn't passed its point of no return "+
		"and isn't parked in its undo: wisp workflow cancel "+id+" undoes it")

	if _, err := st.DB.Exec("UPDATE workflow_run SET undo = 1, reason = 'couldn''t tell whether b happened' WHERE id = ?", string(r.ID)); err != nil {
		t.Fatal(err)
	}
	out := stdoutOf(t, func() { err = RunWorkflow([]string{"cancel", "--abandon", id}) })
	if err != nil {
		t.Fatalf("cancel --abandon = %v", err)
	}
	if got := stateOf(t, r.ID); got != run.Failed {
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
	for state, want := range map[run.State]string{
		run.Cancelled: "",
		run.Running:   "run aaaa1111 was cut short before it was cancelled: wisp workflow cancel aaaa1111 cancels it",
		run.Undoing:   "run aaaa1111 was cut short while it was undone: wisp workflow cancel aaaa1111 finishes the undo",
		run.Completed: "run aaaa1111 wasn't cancelled: it ended completed",
	} {
		err := cancelOutcome(builtRun("aaaa1111", "add", "P", state, time.Minute))
		if got := fmt.Sprint(err); (want == "" && err != nil) || (want != "" && got != want) {
			t.Errorf("%s: cancelOutcome = %v, want %q", state, err, want)
		}
	}
}

// list and show never print a run's environment: a sentinel value in it,
// secret-named or not, appears nowhere in their output.
func TestListAndShowNeverPrintTheEnvironment(t *testing.T) {
	r := builtRun("aaaa1111", "add", "P", run.Parked, time.Minute, "records", "done", "checkout:backend", "pending")
	r.Env = []string{"GH_TOKEN=sentinel-7f3a", "PLAIN=sentinel-7f3a"}
	r.Reason = "stopped by Ctrl-C"
	var b bytes.Buffer
	printRuns(&b, []run.Run{r}, wfNow, aliveIfLive)
	printRun(&b, r, wfNow, aliveIfLive)
	if strings.Contains(b.String(), "sentinel") || !strings.Contains(b.String(), "aaaa1111") {
		t.Errorf("list and show printed:\n%s\nwant the run, and no environment", b.String())
	}
}
