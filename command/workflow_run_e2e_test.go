package command

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/lock"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/testkit"
)

// These run test/steps, the workflow a test build of wispd has (see
// apps/wispd's workflows_wisptest.go): `wisp _test-run <task> <dir>`
// has wispd run it, writing <dir>/step1 to step4, each holding who ran
// it and WISP_TEST_TOKEN; its pivot is step3.
// WISP_FAIL_ACTIVITY=test/steps/step2=pause stops it after step2's file
// is written, until the test removes the pause file. A test signals only
// the wisp it started, by its own pid.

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
	s.T.Helper()
	return s.startIn(s.Home, env, args...)
}

// startIn is start, in dir.
func (s *sandbox) startIn(dir string, env []string, args ...string) *runningWisp {
	s.T.Helper()
	return s.launch(dir, env, nil, nil, args...)
}

// startGroup is start, with wisp leading a process group of its own, as
// a shell's foreground job does: signalGroup reaches wisp and every
// process it starts in its group, as Ctrl-C in a terminal does.
func (s *sandbox) startGroup(env []string, args ...string) *runningWisp {
	s.T.Helper()
	return s.launch(s.Home, env, &syscall.SysProcAttr{Setpgid: true}, nil, args...)
}

// startWithInput is start, with stdin read from input.
func (s *sandbox) startWithInput(env []string, input string, args ...string) *runningWisp {
	s.T.Helper()
	return s.launch(s.Home, env, nil, strings.NewReader(input), args...)
}

// launch starts wisp args… in dir, with attr (nil for none) and stdin
// (nil for none).
func (s *sandbox) launch(dir string, env []string, attr *syscall.SysProcAttr, stdin io.Reader, args ...string) *runningWisp {
	s.T.Helper()
	s.StartWispd()
	w := &runningWisp{s: s, exited: make(chan struct{})}
	w.cmd = exec.Command(s.Bin, args...)
	w.cmd.Dir = dir
	w.cmd.Env = slices.Concat(s.Env, testkit.ForbidStoreFor(args), s.CLIEnv, env)
	w.cmd.Stdout, w.cmd.Stderr = w, w
	w.cmd.SysProcAttr = attr
	w.cmd.Stdin = stdin
	if err := w.cmd.Start(); err != nil {
		s.T.Fatal(err)
	}
	go func() {
		err := w.cmd.Wait()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			w.code = exit.ExitCode()
		}
		close(w.exited)
	}()
	s.T.Cleanup(func() {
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
	w.s.T.Helper()
	if err := w.cmd.Process.Signal(sig); err != nil {
		w.s.T.Fatal(err)
	}
}

// signalGroup sends sig to the process group startGroup made for the
// wisp this test started: the test's own group, led by that wisp's pid.
func (w *runningWisp) signalGroup(sig syscall.Signal) {
	w.s.T.Helper()
	if w.cmd.SysProcAttr == nil || !w.cmd.SysProcAttr.Setpgid {
		w.s.T.Fatal("signalGroup needs a wisp started by startGroup")
	}
	if err := syscall.Kill(-w.cmd.Process.Pid, sig); err != nil {
		w.s.T.Fatal(err)
	}
}

// waitForLine waits until its output has a line containing text.
func (w *runningWisp) waitForLine(text string) {
	w.s.T.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(w.output(), text) {
		select {
		case <-w.exited:
			if strings.Contains(w.output(), text) {
				return
			}
			w.s.T.Fatalf("wisp exited %d without saying %q:\n%s", w.code, text, w.output())
		default:
		}
		if time.Now().After(deadline) {
			w.s.T.Fatalf("timed out waiting for %q; wisp said:\n%s", text, w.output())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// wait waits for it to exit, and gives its output and exit code.
func (w *runningWisp) wait() (string, int) {
	w.s.T.Helper()
	select {
	case <-w.exited:
	case <-time.After(30 * time.Second):
		w.s.T.Fatalf("wisp %v still running after 30s:\n%s", w.cmd.Args[1:], w.output())
	}
	return w.output(), w.code
}

// pauseFiles are the failpoint's pause files in the sandbox's state.
func (s *sandbox) pauseFiles() []string {
	files, _ := filepath.Glob(s.Path("state/wisp/paused-*"))
	return files
}

// waitForPause waits for a run to pause, and gives its pause file.
func (s *sandbox) waitForPause() string {
	s.T.Helper()
	var files []string
	s.WaitFor("a run to pause", func() bool { files = s.pauseFiles(); return len(files) > 0 })
	if len(files) != 1 {
		s.T.Fatalf("%d runs paused, want 1: %v", len(files), files)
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
	s.T.Helper()
	return s.Run(s.Home, "sqlite3", s.Path("state/wisp/wisp.db"), query)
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

// cutShortAtStep2 stores a test/steps run of the user's on task K,
// writing its files in dir, as a process that stopped after step2 left
// it: step1 and step2 done, their files written, owned by a process that
// no longer runs, holding its lock. The sandbox's wispd, already running,
// leaves it as it is. It gives the run.
func cutShortAtStep2(t *testing.T, s *sandbox, dir string) run.Run {
	t.Helper()
	s.StartWispd()
	return s.storeSteps(dir, "test:K", "K", stoppedOwner())
}

// stoppedOwner is a process that has stopped: this test's pid, at a start
// time it never had.
func stoppedOwner() run.Owner {
	return run.Owner{PID: os.Getpid(), Started: "Thu Jan  1 00:00:00 1970"}
}

// olderBuilds is what storeSteps writes in the files of the steps it
// stores done: no step of test/steps writes it, so a step done again
// shows.
const olderBuilds = "written by the older build\n"

// storeSteps stores a test/steps run of the user's on lock key key, its
// task id, named task, with step1 and step2 done and their files written
// in dir (olderBuilds), as owner left it, owner zero for none. Its
// environment is the sandbox's with WISP_TEST_MARK=stored. It holds its
// lock.
func (s *sandbox) storeSteps(dir, key, task string, owner run.Owner) run.Run {
	s.T.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		s.T.Fatal(err)
	}
	now := time.Now()
	id := qid.NewOf[qid.Run](now)
	r := run.Run{
		ID: id, DisplayID: id.DisplayID(), Workflow: "test/steps", Version: 1, TaskID: qid.Qid(key), Task: task,
		Caller: actor.Actor{Kind: actor.User}, Env: append(slices.Clone(s.Env), "WISP_TEST_MARK=stored"), State: run.Running, Pivot: 3, Owner: owner, Epoch: 1,
		StartedAt: now, UpdatedAt: now,
	}
	for i, name := range steps {
		file := filepath.Join(dir, name)
		args, err := json.Marshal(map[string]string{"file": file})
		if err != nil {
			s.T.Fatal(err)
		}
		a := activity.Row{Seq: i + 1, Name: name, Kind: activity.Checked, Args: args, State: activity.Pending}
		if i < 2 {
			a.State, a.Attempts, a.StartedAt, a.FinishedAt = activity.Done, 1, now, now
			if err := os.WriteFile(file, []byte(olderBuilds), 0o600); err != nil {
				s.T.Fatal(err)
			}
		}
		r.Activities = append(r.Activities, a)
	}
	st := s.store()
	defer st.Close()
	tx, err := st.DB.Begin()
	if err != nil {
		s.T.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := run.Insert(tx, r); err != nil {
		s.T.Fatal(err)
	}
	if _, err := lock.Take(tx, key, id.Qid()); err != nil {
		s.T.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		s.T.Fatal(err)
	}
	return r
}

// A run an older build left goes on in wispd: an older build handed a
// run off to its `wisp _run`, releasing it first, and this build has no
// such command, an unknown command (exits.golden's "unknown command"), so
// the run is left released, with no owner. wispd finishes it as it starts
// next, as its stored caller, doing again nothing that was done.
func TestARunAnOlderBuildLeftIsFinishedByWispdAsItStarts(t *testing.T) {
	s := newSandbox(t, "")
	s.StartWispd()
	dir := s.Path("one")
	s.storeSteps(dir, "test:K", "K", run.Owner{}) // released by an older build's hand-off
	if got := s.query("SELECT state, owner_pid IS NULL FROM workflow_run"); got != "running|1" {
		t.Fatalf("the run is %q, want it left released", got)
	}
	s.RestartWispd()
	s.WaitFor("the next wispd to finish the run", func() bool { return s.query("SELECT state FROM workflow_run") == "completed" })
	finishedAsStored(t, dir)
}

// finishedAsStored fails unless the steps in dir were finished as
// storeSteps stored their run: step1 and step2 as the older build left
// them, not done again, and step3 and step4 written as the user, with
// the run's stored environment.
func finishedAsStored(t *testing.T, dir string) {
	t.Helper()
	got := stepFiles(dir)
	for _, step := range []string{"step1", "step2"} {
		if got[step] != strings.TrimSuffix(olderBuilds, "\n") {
			t.Errorf("%s holds %q, want it as the older build left it: done, so not done again", step, got[step])
		}
	}
	for _, step := range []string{"step3", "step4"} {
		if !strings.HasPrefix(got[step], "caller=user ") || !strings.HasSuffix(got[step], " mark=stored") {
			t.Errorf("%s holds %q, want it written as the user with the run's stored WISP_TEST_MARK", step, got[step])
		}
	}
}

// With wispd running, a run an older build's command left as that
// command stopped holds its task until a start meets it: wispd then
// finishes it, as its stored caller, and the start is told the task is
// busy, as wisp add, remove, archive, rename and migrate are.
func TestAStartThatMeetsAnOlderBuildsRunHasWispdFinishIt(t *testing.T) {
	s := newSandbox(t, "")
	s.Env = append(s.Env, "WISP_TEST_RESUME=manual")
	s.StartWispd()
	one := s.Path("one")
	r := cutShortAtStep2(t, s, one)
	s.RestartWispd() // it leaves the run as it is (WISP_TEST_RESUME=manual)
	if got := s.query("SELECT state FROM workflow_run"); got != "running" {
		t.Fatalf("after wispd started again the run is %q, want it left running", got)
	}
	out, code := s.start(nil, "_test-run", "K", s.Path("two")).wait()
	if want := "wisp: K is busy: test/steps run " + r.DisplayID; code != 1 || !strings.Contains(out, want) {
		t.Errorf("the start exited %d, want 1 saying %q:\n%s", code, want, out)
	}
	s.WaitFor("wispd to finish the run", func() bool {
		return s.query("SELECT state FROM workflow_run WHERE id = '"+string(r.ID)+"'") == "completed"
	})
	finishedAsStored(t, one)
	if out, code := s.start(nil, "_test-run", "K", s.Path("two")).wait(); code != 0 {
		t.Errorf("the start after it exited %d:\n%s", code, out)
	}
	wantSteps(t, s.Path("two"), steps...)
}

// wisp resume meets a run cut short that holds its task by having wispd
// finish it, as its stored caller, with the environment it stored (F14),
// and, as the user resumes the user's own run, the user's secret-named
// variables, as wisp workflow resume would; it follows it to its end,
// then resumes the task.
func TestResumeHasWispdFinishARunCutShortHoldingItsTask(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "T", "--no-attach"); err != nil {
		t.Fatalf("wisp add T: %v\n%s", err, out)
	}
	tid := s.query("SELECT id FROM task WHERE name = 'T'")
	dir := s.Path("one")
	r := s.storeSteps(dir, tid, "T", stoppedOwner())
	_, stderr, code := s.WispSplit("wisp resume T", s.Home, []string{"WISP_TEST_TOKEN=the-resumer", "WISP_TEST_MARK=the-resumer"}, "", "resume", "T", "--no-attach")
	if code != 0 {
		t.Fatalf("wisp resume T exited %d:\n%s", code, stderr)
	}
	if want := "wisp: finishing the test/steps of T that was cut short (run " + r.DisplayID + ")\n"; !strings.HasPrefix(stderr, want) {
		t.Errorf("wisp resume said:\n%s\nwant it to start %q", stderr, want)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE id = '" + string(r.ID) + "'"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
	finishedAsStored(t, dir)
	for step, text := range stepFiles(dir) {
		if (step == "step3" || step == "step4") && !strings.Contains(text, " token=the-resumer ") {
			t.Errorf("%s holds %q, want the resumer's WISP_TEST_TOKEN: the user's own run", step, text)
		}
	}
}
