package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
	"wisp/lib/wire"
)

// An agent may resume or cancel only a run an agent of its own task
// started, and may never abandon one. The user's run, cut short, is left
// as it is; the agent's own parked run it resumes, still as itself.
func TestAnAgentCantResumeTheUsersRun(t *testing.T) {
	s := newSandbox(t, testkit.AgentShell)
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "T", "--no-attach"); err != nil {
		t.Fatalf("wisp add T: %v\n%s", err, out)
	}
	agent := s.Pane("T", "agent")
	users := s.Path("one")
	cutShortAtStep2(t, s, users)
	id := s.query("SELECT display_id FROM workflow_run WHERE task = 'K'")
	before := s.query("SELECT state, owner_pid, epoch, cancel FROM workflow_run WHERE task = 'K'")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"workflow", "resume", id}, "agents can't resume that run: another caller started it; ask the user"},
		{[]string{"workflow", "cancel", id}, "agents can't cancel that run: another caller started it; ask the user"},
		{[]string{"workflow", "cancel", "--abandon", id}, "agents can't abandon a run: it leaves the work half done; ask the user"},
	} {
		out, err := s.AsAgentIn(agent, s.Home, nil, c.args...)
		refused(t, c.args, out, err, c.want)
	}
	if after := s.query("SELECT state, owner_pid, epoch, cancel FROM workflow_run WHERE task = 'K'"); after != before {
		t.Errorf("the user's run changed from %q to %q", before, after)
	}
	wantSteps(t, users, "step1", "step2")

	// The agent's own run parks at step4, past its pivot; the agent
	// resumes it, and it finishes as the agent.
	own := s.Path("own")
	out, err := s.AsAgentIn(agent, s.Home, []string{"WISP_FAIL_ACTIVITY=test/steps/step4=conflict"}, "_test-run", "A", own)
	if err == nil || !strings.Contains(out, "test/steps parked at step4") {
		t.Fatalf("the agent's run: %v, want it parked at step4:\n%s", err, out)
	}
	ownID := s.query("SELECT display_id FROM workflow_run WHERE task = 'A'")
	if out, err := s.AsAgentIn(agent, s.Home, nil, "workflow", "resume", ownID); err != nil {
		t.Fatalf("the agent's resume of its own run: %v\n%s", err, out)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE task = 'A'"); got != "completed" {
		t.Errorf("the agent's run is %q, want completed", got)
	}
	wantSteps(t, own, steps...)
	if text := stepFiles(own)["step4"]; !strings.HasPrefix(text, "caller=agent task=qid::task:") {
		t.Errorf("step4 ran as %q, want the agent of T", text)
	}
}

// show follows a run another process runs until it ends; Ctrl-C stops
// watching, exits 0 and leaves the run alone.
func TestShowFollowsARunUntilItEnds(t *testing.T) {
	s := newSandbox(t, "")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", s.Path("one"))
	pause := s.waitForPause()
	id := s.query("SELECT display_id FROM workflow_run")

	stopped := s.start(nil, "workflow", "show", id)
	stopped.waitForLine("state     running (pid ")
	stopped.signal(os.Interrupt)
	if out, code := stopped.wait(); code != 0 {
		t.Errorf("show stopped by Ctrl-C exited %d, want 0:\n%s", code, out)
	}

	show := s.start(nil, "workflow", "show", id)
	show.waitForLine("state     running (pid ")
	os.Remove(pause)
	out, code := show.wait()
	if code != 0 || !strings.Contains(out, "state     completed\n") || !strings.Contains(out, "4. step4  done\n") {
		t.Errorf("show exited %d, want 0 once the run completed:\n%s", code, out)
	}
	if out, code := w.wait(); code != 0 {
		t.Errorf("the run exited %d:\n%s", code, out)
	}
}

// show reads the run through wispd, never the store: it shows a run
// paused at a checked activity running, then completed once it goes on.
func TestWorkflowShowWatchesThroughWispd(t *testing.T) {
	s := newSandbox(t, "")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", s.Path("one"))
	pause := s.waitForPause()
	id := s.query("SELECT display_id FROM workflow_run")

	s.CLIEnv = []string{"WISP_FORBID_STORE=1"}
	show := s.start(nil, "workflow", "show", id)
	show.waitForLine("state     running (pid ")
	os.Remove(pause)
	out, code := show.wait()
	if code != 0 || !strings.Contains(out, "state     completed\n") || !strings.Contains(out, "4. step4  done\n") {
		t.Errorf("show exited %d, want 0 once the run completed:\n%s", code, out)
	}
	if list, _, code := s.WispSplit("list --all", s.Home, nil, "", "workflow", "list", "--all"); code != 0 || !strings.Contains(list, id) {
		t.Errorf("workflow list --all exited %d, want the run:\n%s", code, list)
	}
	if out, code := w.wait(); code != 0 {
		t.Errorf("the run exited %d:\n%s", code, out)
	}
}

// cancel asks a run another process runs to cancel, and follows it until
// its owner has undone it.
func TestCancelAsksARunningRunAndFollowsIt(t *testing.T) {
	s := newSandbox(t, "")
	dir := s.Path("one")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", dir)
	pause := s.waitForPause()
	id := s.query("SELECT display_id FROM workflow_run")

	c := s.start(nil, "workflow", "cancel", id)
	c.waitForLine("wisp: asked run " + id + " to cancel")
	os.Remove(pause)
	out, code := c.wait()
	if code != 0 || !strings.Contains(out, "state     cancelled\n") {
		t.Errorf("cancel exited %d, want 0 once the run was cancelled:\n%s", code, out)
	}
	if out, code := w.wait(); code != 1 || !strings.Contains(out, "wisp: cancelled: test/steps of K undone") {
		t.Errorf("the run exited %d, want 1, cancelled:\n%s", code, out)
	}
	wantSteps(t, dir)
}

// These run test/steps in wispd: `wisp _test-run <task> <dir>` sends it to
// wispd (apps/wispd's workflows_wisptest.go) and watches it. Each step
// writes its file with who ran it, SECRET_TOKEN and WISP_TEST_TOKEN, as
// the run's environment has them. The CLI never opens the store
// (WISP_FORBID_STORE): the run is wispd's.

// runsInWispd has the sandbox's commands fail if they open the store.
func runsInWispd(s *sandbox) { s.CLIEnv = []string{"WISP_FORBID_STORE=1"} }

// Before the pivot, the first Ctrl-C has wispd cancel the run: it undoes
// what it did, and the command ends with the cancel.
func TestTheFirstCtrlCBeforeThePivotCancels(t *testing.T) {
	s := newSandbox(t, "")
	runsInWispd(s)
	dir := s.Path("one")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", dir)
	pause := s.waitForPause()
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling: finishing step2, then undoing")
	os.Remove(pause)
	out, code := w.wait()
	if code != 1 || !strings.HasSuffix(out, "wisp: cancelled: test/steps of K undone\n") {
		t.Errorf("exit %d, want 1 ending with the cancel:\n%s", code, out)
	}
	wantSteps(t, dir)
	if got := s.query("SELECT state FROM workflow_run"); got != "cancelled" {
		t.Errorf("the run is %q, want cancelled", got)
	}
}

// Past the pivot, the first Ctrl-C can't cancel: wispd says the run
// finishes, and it does.
func TestTheFirstCtrlCAfterThePivotSaysFinishing(t *testing.T) {
	s := newSandbox(t, "")
	runsInWispd(s)
	dir := s.Path("one")
	w := s.start([]string{pauseAt("step3")}, "_test-run", "K", dir)
	pause := s.waitForPause()
	w.signal(os.Interrupt)
	w.waitForLine("wisp: past the point of no return; finishing")
	os.Remove(pause)
	if out, code := w.wait(); code != 0 {
		t.Errorf("exit %d, want 0:\n%s", code, out)
	}
	wantSteps(t, dir, steps...)
	if got := s.query("SELECT state FROM workflow_run"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
}

// startedPastThePivot starts test/steps on K in dir, paused after step3,
// and Ctrl-Cs it twice: it gives the command, stopped watching, its
// output, and the run's display id.
func startedPastThePivot(t *testing.T, s *sandbox, dir string) (out, id string) {
	t.Helper()
	w := s.start([]string{pauseAt("step3")}, "_test-run", "K", dir)
	s.waitForPause()
	w.signal(os.Interrupt)
	w.waitForLine("wisp: past the point of no return; finishing")
	w.signal(os.Interrupt)
	out, code := w.wait()
	id = s.query("SELECT display_id FROM workflow_run")
	if want := "wisp: stopped watching; the run goes on: wisp workflow show " + id + "\n"; code != 1 || !strings.HasSuffix(out, want) {
		t.Errorf("exit %d, want 1 ending %q:\n%s", code, want, out)
	}
	return out, id
}

// The second Ctrl-C stops watching and gives the prompt back; the run
// goes on in wispd.
func TestASecondCtrlCStopsWatching(t *testing.T) {
	s := newSandbox(t, "")
	runsInWispd(s)
	dir := s.Path("one")
	startedPastThePivot(t, s, dir)
	s.removePauses()
	s.WaitFor("the run to complete in wispd", func() bool {
		return s.query("SELECT state FROM workflow_run") == "completed"
	})
	wantSteps(t, dir, steps...)
}

// wisp workflow show watches a run it stopped watching again, until it
// ends.
func TestWorkflowShowWatchesAgain(t *testing.T) {
	s := newSandbox(t, "")
	runsInWispd(s)
	_, id := startedPastThePivot(t, s, s.Path("one"))
	show := s.start(nil, "workflow", "show", id)
	show.waitForLine("state     running (pid ")
	s.removePauses()
	out, code := show.wait()
	if code != 0 || !strings.Contains(out, "state     completed\n") || !strings.Contains(out, "4. step4  done\n") {
		t.Errorf("show exited %d, want 0 once the run completed:\n%s", code, out)
	}
}

// wispd restarting mid-run cuts the command's stream short: the command
// reaches the next wispd, which finishes the run, and ends with the run.
func TestTheStreamReconnectsAcrossARestart(t *testing.T) {
	s := newSandbox(t, "")
	runsInWispd(s)
	dir := s.Path("one")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", dir)
	pause := s.waitForPause()
	old := s.Wispd
	if err := client.New(s.Socket()).Do(context.Background(), client.CommandBudget, http.MethodPost, wire.PathRestart, nil, nil); err != nil {
		t.Fatal(err)
	}
	os.Remove(pause) // the old wispd releases the run once step2 ends
	if code := old.ExitCode(t); code != 75 {
		t.Errorf("the old wispd exited %d, want 75 (restart)", code)
	}
	s.WaitFor("the command to kick launchd", func() bool { return s.Launchctl.Kicked() > 0 })
	s.RestartWispd() // what launchd does
	// The next wispd resumes the run as it starts: the command, reaching
	// it again, ends as the run does. What the run writes before the
	// command reads it again isn't kept once the run ends.
	out, code := w.wait()
	if code != 0 || !strings.Contains(out, "wisp: wrote "+filepath.Join(dir, "step2")+"\n") || strings.Contains(out, "stopped watching") {
		t.Errorf("exit %d, want 0, having watched the run from its start to its end:\n%s", code, out)
	}
	wantSteps(t, dir, steps...)
	if got := s.query("SELECT state FROM workflow_run"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
}

// A run's environment is stored without its secret-named variables; its
// steps see them, sent with the command.
func TestTheEnvIsStoredWithoutSecrets(t *testing.T) {
	s := newSandbox(t, "")
	runsInWispd(s)
	dir := s.Path("one")
	w := s.start([]string{"SECRET_TOKEN=x", "PLAIN_SETTING=y", pauseAt("step1")}, "_test-run", "K", dir)
	s.waitForPause()
	// The run's environment is stored until it ends.
	if env := s.query("SELECT env FROM workflow_run"); !strings.Contains(env, "PLAIN_SETTING=y") || strings.Contains(env, "SECRET_TOKEN") {
		t.Errorf("the stored environment is %q, want PLAIN_SETTING and no SECRET_TOKEN", env)
	}
	s.removePauses()
	if out, code := w.wait(); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := stepFiles(dir)["step1"]; !strings.Contains(got, " secret=x ") {
		t.Errorf("step1 holds %q, want it to have seen SECRET_TOKEN=x", got)
	}
}

// wisp workflow resume sends the resumer's environment: the run's secret
// names are filled from it, its other variables are the run's own.
func TestWorkflowResumeFillsSecretsFromTheResumer(t *testing.T) {
	s := newSandbox(t, "")
	runsInWispd(s)
	dir := s.Path("one")
	w := s.start([]string{"WISP_FAIL_ACTIVITY=test/steps/step4=conflict", "SECRET_TOKEN=one"}, "_test-run", "K", dir)
	if out, code := w.wait(); code != 1 || !strings.Contains(out, "test/steps parked at step4") {
		t.Fatalf("exit %d, want 1, parked at step4:\n%s", code, out)
	}
	id := s.query("SELECT display_id FROM workflow_run")
	// What step4 found is dealt with: its file goes, so the resumed run
	// writes it again.
	if err := os.Remove(filepath.Join(dir, "step4")); err != nil {
		t.Fatal(err)
	}
	r := s.start([]string{"SECRET_TOKEN=two"}, "workflow", "resume", id)
	out, code := r.wait()
	if code != 0 || !strings.Contains(out, "state     completed\n") {
		t.Errorf("resume exited %d, want 0 showing the run completed:\n%s", code, out)
	}
	got := stepFiles(dir)
	for step, want := range map[string]string{"step1": "secret=one", "step2": "secret=one", "step3": "secret=one", "step4": "secret=two"} {
		if !strings.Contains(got[step], " "+want+" ") {
			t.Errorf("%s holds %q, want %q", step, got[step], want)
		}
	}
}

// wisp workflow cancel of an interrupted run has wispd undo it, and shows
// it cancelled.
func TestCancelOfAnInterruptedRunUndoesItInWispd(t *testing.T) {
	s := newSandbox(t, "")
	dir := s.Path("one")
	cutShortAtStep2(t, s, dir)
	id := s.query("SELECT display_id FROM workflow_run WHERE task = 'K'")
	runsInWispd(s)
	out, code := s.start(nil, "workflow", "cancel", id).wait()
	if code != 0 || !strings.Contains(out, "state     cancelled\n") {
		t.Errorf("cancel exited %d, want 0 showing the run cancelled:\n%s", code, out)
	}
	wantSteps(t, dir)
}

// Past its pivot a parked run can't be cancelled; --abandon ends it,
// undoing nothing, through wispd.
func TestAbandonEndsAParkedRunInWispd(t *testing.T) {
	s := newSandbox(t, "")
	runsInWispd(s)
	dir := s.Path("one")
	if out, code := s.start([]string{"WISP_FAIL_ACTIVITY=test/steps/step4=conflict"}, "_test-run", "K", dir).wait(); code != 1 {
		t.Fatalf("exit %d, want 1, parked:\n%s", code, out)
	}
	id := s.query("SELECT display_id FROM workflow_run")
	out, code := s.start(nil, "workflow", "cancel", id).wait()
	if want := "wisp: run " + id + " is past the point of no return: wisp workflow resume " + id +
		" finishes it, or wisp workflow cancel --abandon " + id + " leaves it as it is\n"; code != 1 || out != want {
		t.Errorf("cancel exited %d, want 1 saying %q:\n%s", code, want, out)
	}
	out, code = s.start(nil, "workflow", "cancel", "--abandon", id).wait()
	if code != 0 || !strings.Contains(out, "state     failed\n") || !strings.Contains(out, "error     abandoned\n") {
		t.Errorf("cancel --abandon exited %d, want 0 showing the run abandoned:\n%s", code, out)
	}
	wantSteps(t, dir, steps...)
}

// restartAround has the sandbox's wispd restart, as an upgrade does: it
// asks it to (POST /v1/restart), runs then before old exits, waits for it
// to exit 75 and for a command to kick launchd, and starts the next, as
// launchd would.
func restartAround(t *testing.T, s *sandbox, then func()) {
	t.Helper()
	old := s.Wispd
	if err := client.New(s.Socket()).Do(context.Background(), client.CommandBudget, http.MethodPost, wire.PathRestart, nil, nil); err != nil {
		t.Fatal(err)
	}
	then()
	if code := old.ExitCode(t); code != 75 {
		t.Errorf("the old wispd exited %d, want 75 (restart)", code)
	}
	s.WaitFor("a command to kick launchd", func() bool { return s.Launchctl.Kicked() > 0 })
	s.RestartWispd()
}

// A first Ctrl-C while wispd restarts, once it has released the run, is
// the next wispd's: it undoes the run, and the command ends cancelled.
func TestACtrlCWhileWispdRestartsCancelsTheRun(t *testing.T) {
	s := newSandbox(t, "")
	runsInWispd(s)
	dir, other := s.Path("one"), s.Path("two")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", dir)
	// L, paused, keeps the old wispd restarting once it has released K.
	l := s.start([]string{pauseAt("step1")}, "_test-run", "L", other)
	s.WaitFor("both runs to pause", func() bool { return len(s.pauseFiles()) == 2 })
	k := s.query("SELECT display_id FROM workflow_run WHERE task = 'K'")
	restartAround(t, s, func() {
		os.Remove(s.Path("state/wisp/paused-" + k))
		s.WaitFor("K to be released", func() bool {
			return s.query("SELECT owner_pid IS NULL FROM workflow_run WHERE task = 'K'") == "1"
		})
		w.signal(os.Interrupt)
		s.WaitFor("K to be asked to cancel", func() bool {
			return s.query("SELECT cancel FROM workflow_run WHERE task = 'K'") == "1"
		})
		s.removePauses()
	})
	out, code := w.wait()
	if code != 1 || !strings.Contains(out, "wisp: cancelled: test/steps of K undone\n") {
		t.Errorf("exit %d, want 1, cancelled:\n%s", code, out)
	}
	wantSteps(t, dir)
	if got := s.query("SELECT state FROM workflow_run WHERE task = 'K'"); got != "cancelled" {
		t.Errorf("K is %q, want cancelled", got)
	}
	if out, code := l.wait(); code != 0 {
		t.Errorf("L exited %d, want 0: the next wispd finished it:\n%s", code, out)
	}
}

// wisp workflow show reads the run again across a restart, and follows it
// to its end in the next wispd.
func TestWorkflowShowReconnectsAcrossARestart(t *testing.T) {
	s := newSandbox(t, "")
	runsInWispd(s)
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", s.Path("one"))
	pause := s.waitForPause()
	id := s.query("SELECT display_id FROM workflow_run")
	show := s.start(nil, "workflow", "show", id)
	show.waitForLine("state     running (pid ")
	restartAround(t, s, func() { os.Remove(pause) })
	out, code := show.wait()
	if code != 0 || !strings.Contains(out, "state     completed\n") || !strings.Contains(out, "4. step4  done\n") {
		t.Errorf("show exited %d, want 0 once the run completed in the next wispd:\n%s", code, out)
	}
	if out, code := w.wait(); code != 0 {
		t.Errorf("the run exited %d:\n%s", code, out)
	}
}

// stepsRun stores a test/steps run of the user's on task K, in an
// isolated state whose wispd (a test build's) runs test/steps: its pivot
// step3, its first done steps done and the rest pending, in state. It
// gives the run.
func stepsRun(t *testing.T, state run.State, done int) run.Run {
	t.Helper()
	w := testkit.IsolatedState(t)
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
	p, err := client.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	r, err := client.New(p.Socket).Run(context.Background(), client.ReadBudget, string(id.Qid()))
	if err != nil {
		t.Fatal(err)
	}
	return r.State
}

// workflowIn runs wisp workflow with args, in the test's own folder, and
// gives its stdout, failing the test unless it succeeded.
func workflowIn(t *testing.T, args ...string) string {
	t.Helper()
	stdout, stderr, code := wispIn(t, t.TempDir(), append([]string{"workflow"}, args...)...)
	if code != 0 {
		t.Fatalf("wisp workflow %v: exit %d, stderr %q", args, code, stderr)
	}
	return stdout
}

func TestResumeAndCancelOfAnEndedRunAreConflicts(t *testing.T) {
	r := stepsRun(t, run.Completed, 4)
	want := "run " + r.DisplayID + " has ended (completed)"
	for _, args := range [][]string{
		{"resume", r.DisplayID}, {"cancel", r.DisplayID}, {"cancel", "--abandon", string(r.ID)},
	} {
		failsSaying(t, t.TempDir(), want, append([]string{"workflow"}, args...)...)
	}
}

// Cancel past the pivot can't undo the run: wispd says how to finish it,
// or to leave it as it is. --abandon then ends it, undoing nothing.
func TestCancelPastThePivotSaysHowToFinish(t *testing.T) {
	r := stepsRun(t, run.Parked, 3)
	id := r.DisplayID
	failsSaying(t, t.TempDir(), "run "+id+" is past the point of no return: "+
		"wisp workflow resume "+id+" finishes it, or wisp workflow cancel --abandon "+id+" leaves it as it is", "workflow", "cancel", id)
	if got := stateOf(t, r.ID); got != "parked" {
		t.Fatalf("the run is %s, want it parked still", got)
	}

	out := workflowIn(t, "cancel", "--abandon", id)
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
	out := workflowIn(t, "cancel", r.DisplayID)
	if got := stateOf(t, r.ID); got != "cancelled" {
		t.Errorf("the run is %s, want cancelled", got)
	}
	if !strings.Contains(out, "state     cancelled\n") {
		t.Errorf("cancel printed:\n%s", out)
	}
	failsSaying(t, t.TempDir(), "run "+r.DisplayID+" has ended (cancelled)", "workflow", "cancel", "--abandon", r.DisplayID)
}

// Before its pivot, a run parked going forward can't be abandoned: cancel
// undoes it. Once its undo parks, as when a probe can't tell what an
// activity left, --abandon ends it, undoing and deleting nothing.
func TestAbandonEndsARunParkedInItsUndo(t *testing.T) {
	r := stepsRun(t, run.Parked, 1)
	id := r.DisplayID
	failsSaying(t, t.TempDir(), "run "+id+" hasn't passed its point of no return "+
		"and isn't parked in its undo: wisp workflow cancel "+id+" undoes it", "workflow", "cancel", "--abandon", id)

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
	out := workflowIn(t, "cancel", "--abandon", id)
	if got := stateOf(t, r.ID); got != "failed" {
		t.Errorf("abandoned, the run is %s, want failed", got)
	}
	if !strings.Contains(out, "error     abandoned\n") {
		t.Errorf("cancel --abandon printed:\n%s", out)
	}
}
