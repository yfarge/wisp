package command

import (
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-session/pane"
	"wisp/lib/wire"
)

// These run test/steps, the workflow a test build of wisp has (see
// workflow_test_wisptest.go): `wisp _test-run <task> <dir>` writes
// <dir>/step1 to step4, each holding who ran it and WISP_TEST_TOKEN; its
// pivot is step3. WISP_FAIL_ACTIVITY=test/steps/step2=pause stops it
// after step2's file is written, until the test removes the pause file.
// A test signals only the wisp it started, by its own pid.

// pauseAt is the failpoint that pauses test/steps after this step.
func pauseAt(step string) string { return "WISP_FAIL_ACTIVITY=test/steps/" + step + "=pause" }

// steps are test/steps' four files.
var steps = []string{"step1", "step2", "step3", "step4"}

// runningWisp is a wisp this test started and hasn't waited for yet.
type runningWisp struct {
	s      *sandbox
	cmd    *exec.Cmd
	mu     sync.Mutex
	out    strings.Builder // stdout and stderr, as they come
	exited chan struct{}
	code   int
}

func (w *runningWisp) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.Write(p)
}

// output is what it has written so far.
func (w *runningWisp) output() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.String()
}

// start starts wisp args… in the sandbox's home with env added to the
// sandbox's. When the test ends, the pause files go, and a wisp still
// running after a while is killed, by its own pid, and waited for.
func (s *sandbox) start(env []string, args ...string) *runningWisp {
	s.t.Helper()
	return s.startIn(s.home, env, args...)
}

// startIn is start, in dir.
func (s *sandbox) startIn(dir string, env []string, args ...string) *runningWisp {
	s.t.Helper()
	return s.launch(dir, env, nil, args...)
}

// startGroup is start, with wisp leading a process group of its own, as
// a shell's foreground job does: signalGroup reaches wisp and every
// process it starts in its group, as Ctrl-C in a terminal does.
func (s *sandbox) startGroup(env []string, args ...string) *runningWisp {
	s.t.Helper()
	return s.launch(s.home, env, &syscall.SysProcAttr{Setpgid: true}, args...)
}

// launch starts wisp args… in dir, with attr (nil for none).
func (s *sandbox) launch(dir string, env []string, attr *syscall.SysProcAttr, args ...string) *runningWisp {
	s.t.Helper()
	s.startWispd()
	w := &runningWisp{s: s, exited: make(chan struct{})}
	w.cmd = exec.Command(s.bin, args...)
	w.cmd.Dir = dir
	w.cmd.Env = slices.Concat(s.env, s.cliEnv, env)
	w.cmd.Stdout, w.cmd.Stderr = w, w
	w.cmd.SysProcAttr = attr
	if err := w.cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	go func() {
		err := w.cmd.Wait()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			w.code = exit.ExitCode()
		}
		close(w.exited)
	}()
	s.t.Cleanup(func() {
		s.removePauses()
		select {
		case <-w.exited:
		case <-time.After(30 * time.Second):
			_ = w.cmd.Process.Kill() // the wisp this test started, by its pid
			<-w.exited
		}
	})
	return w
}

// signal sends sig to the wisp this test started.
func (w *runningWisp) signal(sig os.Signal) {
	w.s.t.Helper()
	if err := w.cmd.Process.Signal(sig); err != nil {
		w.s.t.Fatal(err)
	}
}

// signalGroup sends sig to the process group startGroup made for the
// wisp this test started: the test's own group, led by that wisp's pid.
func (w *runningWisp) signalGroup(sig syscall.Signal) {
	w.s.t.Helper()
	if w.cmd.SysProcAttr == nil || !w.cmd.SysProcAttr.Setpgid {
		w.s.t.Fatal("signalGroup needs a wisp started by startGroup")
	}
	if err := syscall.Kill(-w.cmd.Process.Pid, sig); err != nil {
		w.s.t.Fatal(err)
	}
}

// waitForLine waits until its output has a line containing text.
func (w *runningWisp) waitForLine(text string) {
	w.s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(w.output(), text) {
		select {
		case <-w.exited:
			if strings.Contains(w.output(), text) {
				return
			}
			w.s.t.Fatalf("wisp exited %d without saying %q:\n%s", w.code, text, w.output())
		default:
		}
		if time.Now().After(deadline) {
			w.s.t.Fatalf("timed out waiting for %q; wisp said:\n%s", text, w.output())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// wait waits for it to exit, and gives its output and exit code.
func (w *runningWisp) wait() (string, int) {
	w.s.t.Helper()
	select {
	case <-w.exited:
	case <-time.After(30 * time.Second):
		w.s.t.Fatalf("wisp %v still running after 30s:\n%s", w.cmd.Args[1:], w.output())
	}
	return w.output(), w.code
}

// pauseFiles are the failpoint's pause files in the sandbox's state.
func (s *sandbox) pauseFiles() []string {
	files, _ := filepath.Glob(s.path("state/wisp/paused-*"))
	return files
}

// waitForPause waits for a run to pause, and gives its pause file.
func (s *sandbox) waitForPause() string {
	s.t.Helper()
	var files []string
	s.waitFor("a run to pause", func() bool { files = s.pauseFiles(); return len(files) > 0 })
	if len(files) != 1 {
		s.t.Fatalf("%d runs paused, want 1: %v", len(files), files)
	}
	return files[0]
}

// removePauses lets every paused run go on.
func (s *sandbox) removePauses() {
	for _, f := range s.pauseFiles() {
		os.Remove(f)
	}
}

// query reads one row of the sandbox's database as text, its columns
// joined by "|".
func (s *sandbox) query(query string) string {
	s.t.Helper()
	return s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"), query)
}

// stepFiles are the step files in dir: what each holds, by step, for
// those there.
func stepFiles(dir string) map[string]string {
	got := map[string]string{}
	for _, step := range steps {
		if b, err := os.ReadFile(filepath.Join(dir, step)); err == nil {
			got[step] = strings.TrimSpace(string(b))
		}
	}
	return got
}

// wantSteps checks that dir has exactly these step files.
func wantSteps(t *testing.T, dir string, want ...string) {
	t.Helper()
	var got []string
	for step := range stepFiles(dir) {
		got = append(got, step)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("step files in %s: %v, want %v", dir, got, want)
	}
}

// killedAtStep2 starts test/steps on task K with env, pauses it after
// step2, and kills it: the run is interrupted. It gives the run's dir.
func killedAtStep2(t *testing.T, s *sandbox, env ...string) string {
	t.Helper()
	dir := s.path("one")
	w := s.start(append(env, pauseAt("step2")), "_test-run", "K", dir)
	s.waitForPause()
	w.signal(syscall.SIGKILL)
	if _, code := w.wait(); code != -1 {
		t.Fatalf("the killed wisp exited %d", code)
	}
	s.removePauses()
	// wisp add's own runs may be there too: the killed one is K's.
	if got := s.query("SELECT state FROM workflow_run WHERE task = 'K'"); got != "running" {
		t.Fatalf("the killed run is %q, want running", got)
	}
	return dir
}

func TestCtrlCBeforeThePivotUndoes(t *testing.T) {
	s := newSandbox(t, "")
	dir := s.path("one")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", dir)
	pause := s.waitForPause()
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling: finishing step2, then undoing")
	os.Remove(pause)
	out, code := w.wait()
	if code != 1 || !strings.Contains(out, "wisp: cancelled: test/steps of K undone\n") {
		t.Errorf("exit %d, want 1 saying it was cancelled:\n%s", code, out)
	}
	wantSteps(t, dir)
	if got := s.query("SELECT state FROM workflow_run"); got != "cancelled" {
		t.Errorf("the run is %q, want cancelled", got)
	}
}

func TestCtrlCAfterThePivotFinishes(t *testing.T) {
	s := newSandbox(t, "")
	dir := s.path("one")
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

func TestASecondCtrlCParks(t *testing.T) {
	s := newSandbox(t, "")
	dir := s.path("one")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", dir)
	pause := s.waitForPause()
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling: finishing step2, then undoing")
	w.signal(os.Interrupt)
	id := s.query("SELECT display_id FROM workflow_run")
	w.waitForLine("wisp: stopping after step2; wisp workflow resume " + id + " goes on, wisp workflow cancel " + id + " undoes it")
	os.Remove(pause)
	out, code := w.wait()
	want := "wisp: K: test/steps parked at step3: stopped by Ctrl-C; wisp workflow show " + id + "\n"
	if code != 1 || !strings.HasSuffix(out, want) {
		t.Errorf("exit %d, want 1 ending %q:\n%s", code, want, out)
	}
	if got := s.query("SELECT state, reason, owner_pid IS NULL FROM workflow_run"); got != "parked|stopped by Ctrl-C|1" {
		t.Errorf("the run is %q, want parked by Ctrl-C with no owner", got)
	}
	wantSteps(t, dir, "step1", "step2")
}

// The third Ctrl-C is Go's: the process dies, and the run is interrupted.
func TestAThirdCtrlCEndsTheProcess(t *testing.T) {
	s := newSandbox(t, "")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", s.path("one"))
	s.waitForPause()
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling:")
	w.signal(os.Interrupt)
	w.waitForLine("wisp: stopping after step2")
	w.signal(os.Interrupt)
	out, code := w.wait()
	if code != -1 || w.cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGINT {
		t.Errorf("exit %d, want killed by SIGINT:\n%s", code, out)
	}
	if got := s.query("SELECT state FROM workflow_run"); got != "running" {
		t.Errorf("the run is %q, want running (interrupted)", got)
	}
}

func TestAKilledRunIsInterruptedAndFinishedByTheNextStart(t *testing.T) {
	s := newSandbox(t, "")
	one := killedAtStep2(t, s)
	id := s.query("SELECT display_id FROM workflow_run")
	two := s.path("two")
	_, stderr, code := s.wispSplit("the next start", s.home, nil, "", "_test-run", "K", two)
	if code != 0 {
		t.Fatalf("the next start exited %d:\n%s", code, stderr)
	}
	if want := "wisp: finishing the test/steps of K that was cut short (run " + id + ")\n"; !strings.HasPrefix(stderr, want) {
		t.Errorf("the next start said:\n%s\nwant it to start %q", stderr, want)
	}
	wantSteps(t, one, steps...)
	wantSteps(t, two, steps...)
	if got := s.query("SELECT group_concat(state) FROM workflow_run"); got != "completed,completed" {
		t.Errorf("the runs are %q, want both completed", got)
	}
}

func TestAnAgentDoesntFinishTheUsersInterruptedRun(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "T", "--no-attach"); err != nil {
		t.Fatalf("wisp add T: %v\n%s", err, out)
	}
	one := killedAtStep2(t, s)
	before := s.query("SELECT state, owner_pid, epoch FROM workflow_run")
	out, err := s.asAgentIn(s.pane("T", "agent"), s.home, nil, "_test-run", "K", s.path("two"))
	const want = "wisp: K has an unfinished test/steps started by the user; ask the user"
	if err == nil || !strings.Contains(out, want) {
		t.Errorf("the agent's start: %v, want it to fail saying %q:\n%s", err, want, out)
	}
	if after := s.query("SELECT state, owner_pid, epoch FROM workflow_run"); after != before {
		t.Errorf("the run changed from %q to %q", before, after)
	}
	wantSteps(t, one, "step1", "step2")
	wantSteps(t, s.path("two"))
}

// An agent's run, cut short, is finished by the user's next command, but
// as the agent: each step is checked as whoever started the run.
func TestAResumedRunKeepsItsCaller(t *testing.T) {
	s := newSandbox(t, "")
	one := killedAtStep2(t, s, agentEnv)
	two := s.path("two")
	if out, err := s.wisp(s.home, "_test-run", "K", two); err != nil {
		t.Fatalf("the user's start: %v\n%s", err, out)
	}
	for step, text := range stepFiles(one) {
		if !strings.HasPrefix(text, "caller=agent ") {
			t.Errorf("the agent's run's %s ran as %q, want the agent", step, text)
		}
	}
	wantSteps(t, one, steps...)
	wantSteps(t, two, steps...)
	for step, text := range stepFiles(two) {
		if !strings.HasPrefix(text, "caller=user ") {
			t.Errorf("the user's run's %s ran as %q, want the user", step, text)
		}
	}
}

// Secrets aren't stored: a resumed run takes them from the process that
// resumes it.
func TestAResumedRunTakesSecretsFromTheResumingProcess(t *testing.T) {
	s := newSandbox(t, "")
	one := killedAtStep2(t, s, "WISP_TEST_TOKEN=one")
	if env := s.query("SELECT env FROM workflow_run"); env == "" || strings.Contains(env, "WISP_TEST_TOKEN") {
		t.Errorf("the stored environment is %q, want it without WISP_TEST_TOKEN", env)
	}
	if _, stderr, code := s.wispSplit("the next start", s.home, []string{"WISP_TEST_TOKEN=two"}, "", "_test-run", "K", s.path("two")); code != 0 {
		t.Fatalf("the next start exited %d:\n%s", code, stderr)
	}
	got := stepFiles(one)
	for step, want := range map[string]string{"step1": "token=one", "step2": "token=one", "step3": "token=two", "step4": "token=two"} {
		if !strings.HasSuffix(got[step], want) {
			t.Errorf("%s holds %q, want it to end %q", step, got[step], want)
		}
	}
}

func TestHandOffRunsDetached(t *testing.T) {
	s := newSandbox(t, "")
	t.Cleanup(s.removePauses) // a failure below leaves the detached run paused
	dir := s.path("one")
	// It pauses after step2 in the background, so this returns first.
	out, stderr, code := s.wispSplit("the hand-off", s.home, []string{pauseAt("step2"), "WISP_TEST_TOKEN=one"}, "",
		"_test-run", "K", dir, "--hand-off")
	log := s.path("state/wisp/logs/runs.log")
	id := s.query("SELECT display_id FROM workflow_run")
	if code != 0 || !strings.Contains(out, "wisp: finishing in the background: wisp workflow show "+id+" (log: "+log+")") {
		t.Fatalf("the hand-off exited %d:\n%s%s", code, out, stderr)
	}
	pause := s.waitForPause()
	wantSteps(t, dir, "step1", "step2")
	os.Remove(pause)
	s.waitForDetached()
	wantSteps(t, dir, steps...)
	for step, text := range stepFiles(dir) {
		if !strings.HasSuffix(text, "token=one") {
			t.Errorf("%s holds %q: the detached run didn't see the starter's token", step, text)
		}
	}
	if got := s.query("SELECT state FROM workflow_run"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{" running test/steps of K (run " + id + ")", "wisp: wrote " + filepath.Join(dir, "step4")} {
		if !strings.Contains(string(b), want) {
			t.Errorf("runs.log lacks %q:\n%s", want, b)
		}
	}
}

func TestAFailedHandOffShowsInTmux(t *testing.T) {
	s := newSandbox(t, "")
	s.attach("keep")
	out, stderr, code := s.wispSplit("the hand-off", s.home, []string{"WISP_FAIL_ACTIVITY=test/steps/step4=fail"}, "",
		"_test-run", "K", s.path("one"), "--hand-off")
	if code != 0 {
		t.Fatalf("the hand-off exited %d:\n%s%s", code, out, stderr)
	}
	s.waitForDetached()
	id := s.query("SELECT display_id FROM workflow_run")
	want := "wisp: couldn't finish test/steps of K: parked at step4: failpoint: test/steps/step4 failed; wisp workflow show " + id
	s.waitFor("tmux to show the failure", func() bool {
		out, _ := s.try(s.home, "tmux", "-L", s.sock, "show-messages")
		return strings.Contains(out, want)
	})
}

// An agent's command finishes its task's interrupted run in a foreground
// _run, its child, which runs under the agent's processes while it waits:
// here a harness between the pane and wisp. _run decides its caller from
// its environment alone, which ResumeEnv leaves without AI_AGENT and the
// token, so it runs the run as its stored caller rather than refusing
// itself.
func TestAnAgentsCommandFinishesAnInterruptedRunInItsChild(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add X: %v\n%s", err, out)
	}
	agentPane := s.pane("X", "agent")
	// X's agent, by its token, starts a run from outside any pane, which
	// is cut short: the run's caller is X's agent.
	st := s.store()
	id, err := agent.Start(st, pane.ID(s.tmux("show-options", "-p", "-v", "-t", agentPane, "@ws_pane")),
		qid.Qid(s.query("SELECT id FROM task WHERE name = 'X'")), "claude", "startup", "S1")
	if err != nil {
		t.Fatal(err)
	}
	tok, hash, err := agentcaller.Issue(string(id), rand.Reader)
	if err == nil {
		err = agent.SetTokenHash(st.DB, id, hash)
	}
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	one := killedAtStep2(t, s, wire.EnvAgent+"="+tok)
	// The cut-short run's row keeps its environment, without the token.
	if n := s.query("SELECT count(*) FROM workflow_run WHERE env LIKE '%WISP_AGENT%'"); n != "0" {
		t.Errorf("%s runs store WISP_AGENT, want none", n)
	}
	if n := s.query("SELECT count(*) FROM workflow_run WHERE env IS NOT NULL"); n != "1" {
		t.Errorf("%s runs keep an environment, want the cut-short one", n)
	}
	// A shell script named claude, which the claude adapter recognises,
	// runs wisp, as Claude runs its commands: env runs it after the
	// variables, and it runs the rest.
	harness := s.path("bin/claude")
	s.write("bin/claude", "#!/bin/sh\n\"$@\"\n")
	if err := os.Chmod(harness, 0o755); err != nil {
		t.Fatal(err)
	}
	two := s.path("two")
	if out, err := s.asAgentIn(agentPane, s.home, []string{harness}, "_test-run", "K", two); err != nil {
		t.Fatalf("the agent's start: %v\n%s", err, out)
	}
	wantSteps(t, one, steps...)
	wantSteps(t, two, steps...)
}

func TestRunIsRefusedToAgents(t *testing.T) {
	s := newSandbox(t, "")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", s.path("one"))
	s.waitForPause()
	id := s.query("SELECT display_id FROM workflow_run")
	out, err := s.wispWith(asAgent(nil), s.home, "_run", id)
	refused(t, []string{"_run", id}, out, err, "agents can't run a workflow by its id: only wisp starts it, once it has checked the run; ask the user")
	s.removePauses()
	if out, code := w.wait(); code != 0 {
		t.Errorf("the run exited %d:\n%s", code, out)
	}
}
