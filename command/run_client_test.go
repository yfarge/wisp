package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/common/errs"
	"wisp/lib/gateway/launchd"
	"wisp/lib/wire"
)

// fakeWispd is a wispd for the client's tests: POST /v1/test/start
// answers the run started, its watch answers the updates given, and its
// cancels are counted.
type fakeWispd struct {
	mu      sync.Mutex
	watches int
	cancels int
	body    wire.RunCommand // the cancel's
	// watch answers the n-th watch (from 1); it holds the stream open
	// until the request ends when hold is set.
	watch func(n int) (us []wire.RunUpdate, hold bool)
	// down is how many cancels to answer by closing the connection, as a
	// wispd that has stopped serving does.
	down int
	// run answers GET /v1/runs/{id}, when set, once runGate (when set)
	// is closed.
	run     func() wire.Run
	runGate chan struct{}
	// unheld, when set, hears each held watch end, as the client stops it.
	unheld chan struct{}
	// conflict, when set, answers each cancel: a run past its pivot.
	conflict *wire.Error
	// resume answers the n-th POST /v1/tasks/resume (from 1), when set:
	// what it started, or its refusal.
	resume  func(n int) (wire.Started, *wire.Error)
	resumes int
	// plan answers GET /v1/restore, when set.
	plan *wire.RestorePlan
}

const fakeStart = "/v1/test/start"

var started = wire.Started{ID: "qid::run:r", DisplayID: "rrrr1111"}

func (f *fakeWispd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The whole request is read before the answer, as wispd's handlers
	// read it. A server that answers and closes with the body unread
	// breaks the client's write of the rest (EPIPE, or ENOTCONN on macOS)
	// when the request is more than the server reads at first: a start
	// carries the caller's environment.
	body, _ := io.ReadAll(r.Body)
	switch {
	case r.Method == http.MethodPost && r.URL.Path == fakeStart:
		_ = json.NewEncoder(w).Encode(started)
	case r.Method == http.MethodGet && r.URL.Path == wire.PathRestore && f.plan != nil:
		_ = json.NewEncoder(w).Encode(f.plan)
	case r.Method == http.MethodPost && r.URL.Path == wire.PathResumeTask && f.resume != nil:
		f.mu.Lock()
		f.resumes++
		n := f.resumes
		f.mu.Unlock()
		got, refused := f.resume(n)
		if refused != nil {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(refused)
			return
		}
		_ = json.NewEncoder(w).Encode(got)
	case r.Method == http.MethodPost && r.URL.Path == wire.RunAction(started.ID, wire.RunCancel):
		f.mu.Lock()
		f.cancels++
		gone := f.cancels <= f.down
		_ = json.Unmarshal(body, &f.body)
		f.mu.Unlock()
		if gone {
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
			return
		}
		if f.conflict != nil {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(f.conflict)
			return
		}
		_ = json.NewEncoder(w).Encode(wire.Run{ID: started.ID, DisplayID: started.DisplayID, State: "parked"})
	case r.Method == http.MethodGet && r.URL.Path == wire.PathRun+started.ID && !r.URL.Query().Has("watch") && f.run != nil:
		if f.runGate != nil {
			<-f.runGate
		}
		_ = json.NewEncoder(w).Encode(f.run())
	case r.Method == http.MethodGet && r.URL.Query().Has("watch"):
		f.mu.Lock()
		f.watches++
		n := f.watches
		f.mu.Unlock()
		us, hold := f.watch(n)
		w.Header().Set("Content-Type", "application/x-ndjson")
		enc := json.NewEncoder(w)
		for _, u := range us {
			_ = enc.Encode(u)
			w.(http.Flusher).Flush()
		}
		if hold {
			<-r.Context().Done()
			if f.unheld != nil {
				f.unheld <- struct{}{}
			}
		}
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeWispd) counts() (watches, cancels int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.watches, f.cancels
}

// clientOf serves f, and gives a client of it. reconnect gives the same.
func clientOf(t *testing.T, f *fakeWispd) *client.Client {
	t.Helper()
	p := clienttest.Stub(t, f)
	c := client.New(p.Socket)
	saved := reconnect
	reconnect = func(context.Context) (*client.Client, error) { return c, nil }
	t.Cleanup(func() { reconnect = saved })
	return c
}

// signals has the run's command hear the signals sent on the channel it
// gives, never the process's own.
func signals(t *testing.T) chan os.Signal {
	t.Helper()
	ch := make(chan os.Signal, 4)
	saved := notifySignals
	notifySignals = func(got chan<- os.Signal) func() {
		stop := make(chan struct{})
		go func() {
			for {
				select {
				case s := <-ch:
					got <- s
				case <-stop:
					return
				}
			}
		}()
		return func() { close(stop) }
	}
	t.Cleanup(func() { notifySignals = saved })
	return ch
}

// captured runs f with os.Stdout and os.Stderr each a pipe of its own, and
// gives what f wrote to each.
func captured(t *testing.T, f func()) (stdout, stderr string) {
	t.Helper()
	read := func(p **os.File) func() string {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		saved := *p
		*p = w
		var b bytes.Buffer
		done := make(chan struct{})
		go func() { _, _ = b.ReadFrom(r); close(done) }()
		return func() string { *p = saved; w.Close(); <-done; return b.String() }
	}
	out, errOut := read(&os.Stdout), read(&os.Stderr)
	f()
	return out(), errOut()
}

// A command's run prints each line to the stream the run wrote it to, and
// its end is the command's error.
func TestARunsLinesGoToTheirStreamAndItsEndIsTheError(t *testing.T) {
	signals(t)
	f := &fakeWispd{watch: func(int) ([]wire.RunUpdate, bool) {
		return []wire.RunUpdate{
			{State: &wire.Run{State: "running"}},
			{Line: "wisp: wrote one", Stream: wire.StreamErr},
			{Line: "result", Stream: wire.StreamOut},
			{Line: "", Stream: wire.StreamOut},
			{End: &wire.End{Error: &wire.Error{Code: string(errs.Parked), Message: "K: test/steps parked at step4: no"}}},
		}, false
	}}
	c := clientOf(t, f)
	var err error
	stdout, stderr := captured(t, func() { _, err = runThroughWispd(context.Background(), c, fakeStart, runCommand()) })
	if stdout != "result\n\n" || stderr != "wisp: wrote one\n" {
		t.Errorf("stdout %q, stderr %q; want each line on its own stream", stdout, stderr)
	}
	if errs.CodeOf(err) != errs.Parked || err.Error() != "K: test/steps parked at step4: no" {
		t.Errorf("err = %v, want the run's park", err)
	}
}

// The first Ctrl-C asks wispd to cancel the run, with the command's
// environment, and keeps watching: the run's end is the command's. The
// second stops watching, saying how to watch it again.
func TestTheFirstCtrlCAsksToCancelAndTheSecondStopsWatching(t *testing.T) {
	sigs := signals(t)
	release := make(chan struct{})
	f := &fakeWispd{watch: func(n int) ([]wire.RunUpdate, bool) {
		<-release
		return []wire.RunUpdate{{Line: "wisp: cancelling: finishing step2, then undoing", Stream: wire.StreamErr}}, true
	}}
	c := clientOf(t, f)
	t.Setenv("X_FROM_THE_SHELL", "1")
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = captured(t, func() { _, err = runThroughWispd(context.Background(), c, fakeStart, runCommand()) })
	}()
	sigs <- os.Interrupt
	deadline := time.Now().Add(5 * time.Second)
	for _, cancels := f.counts(); cancels == 0; _, cancels = f.counts() {
		if time.Now().After(deadline) {
			t.Fatal("the first Ctrl-C didn't ask wispd to cancel")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.mu.Lock()
	sent := strings.Join(f.body.Env, "\n")
	f.mu.Unlock()
	if !strings.Contains(sent, "X_FROM_THE_SHELL=1") {
		t.Errorf("the cancel sent env %q, want the command's", sent)
	}
	close(release)
	select {
	case <-done:
		t.Fatalf("the first Ctrl-C ended the command: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	sigs <- os.Interrupt
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the second Ctrl-C didn't stop watching")
	}
	if err == nil || err.Error() != "stopped watching; the run goes on: wisp workflow show rrrr1111" {
		t.Errorf("err = %v, want it stopped watching", err)
	}
	if _, cancels := f.counts(); cancels != 1 {
		t.Errorf("wispd was asked to cancel %d times, want once", cancels)
	}
}

// waitFor waits up to 5 s for ok.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A Ctrl-C on a run past its pivot that no process runs now, as one
// wispd released, says it finishes: no engine runs it to say so. One a
// process runs says nothing here: its engine says it on the run's stream.
func TestCtrlCOnAReleasedRunPastItsPivotSaysSo(t *testing.T) {
	for state, want := range map[string]string{"interrupted": "wisp: past the point of no return; finishing\n", "running": ""} {
		t.Run(state, func(t *testing.T) {
			sigs := signals(t)
			f := &fakeWispd{
				watch: func(int) ([]wire.RunUpdate, bool) { return nil, true },
				run: func() wire.Run {
					return wire.Run{ID: started.ID, DisplayID: started.DisplayID, State: state, OwnerPID: 1}
				},
				conflict: &wire.Error{Code: string(errs.Conflict), Message: "run rrrr1111 is past the point of no return"},
				runGate:  make(chan struct{}),
				unheld:   make(chan struct{}, 1),
			}
			c := clientOf(t, f)
			done := make(chan struct{})
			var stderr string
			go func() {
				defer close(done)
				_, stderr = captured(t, func() { _, _ = runThroughWispd(context.Background(), c, fakeStart, runCommand()) })
			}()
			sigs <- os.Interrupt
			waitFor(t, "the cancel", func() bool { _, cancels := f.counts(); return cancels == 1 })
			sigs <- os.Interrupt // at once: the line is said all the same
			<-f.unheld           // the second Ctrl-C has stopped the watch
			close(f.runGate)     // only now is the run read answered
			<-done
			if got := strings.TrimSuffix(stderr, "wisp: stopped watching; the run goes on: wisp workflow show rrrr1111\n"); got != want {
				t.Errorf("stderr %q, want %q", stderr, want)
			}
		})
	}
}

// A run wispd's runner left interrupted ends its watch with an end that
// says so: the command's error, word for word, and the watch stops there,
// though the run itself hasn't ended. What it adds is the client's side:
// an end is the end, whatever the run's state; the suffix itself is
// runner's (TestTheEndOfAStrandedRunSaysItIsInterrupted).
func TestTheEndOfARunLeftInterruptedIsTheCommandsError(t *testing.T) {
	signals(t)
	msg := "database or disk is full; the run is interrupted: wisp workflow resume rrrr1111 finishes it"
	f := &fakeWispd{watch: func(int) ([]wire.RunUpdate, bool) {
		return []wire.RunUpdate{{End: &wire.End{Error: &wire.Error{Code: string(errs.Internal), Message: msg}}}}, false
	}}
	c := clientOf(t, f)
	var err error
	captured(t, func() { _, err = runThroughWispd(context.Background(), c, fakeStart, runCommand()) })
	if err == nil || err.Error() != msg {
		t.Errorf("err = %v, want %q", err, msg)
	}
	if watches, _ := f.counts(); watches != 1 {
		t.Errorf("watched %d times, want once: the end is the end", watches)
	}
}

// SIGHUP or SIGTERM stops watching, saying nothing; the run goes on.
func TestHangUpStopsWatchingQuietly(t *testing.T) {
	sigs := signals(t)
	f := &fakeWispd{watch: func(int) ([]wire.RunUpdate, bool) { return nil, true }}
	c := clientOf(t, f)
	sigs <- syscall.SIGTERM
	var err error
	_, stderr := captured(t, func() { _, err = runThroughWispd(context.Background(), c, fakeStart, runCommand()) })
	var e *errs.Error
	if !errors.As(err, &e) || !e.Quiet || stderr != "" {
		t.Errorf("err = %v, stderr %q; want a quiet error", err, stderr)
	}
	if _, cancels := f.counts(); cancels != 0 {
		t.Errorf("wispd was asked to cancel %d times, want never", cancels)
	}
}

// A stream cut short, as when wispd restarts, is read again until the
// run's end.
func TestAWatchCutShortReadsTheRunAgain(t *testing.T) {
	signals(t)
	f := &fakeWispd{watch: func(n int) ([]wire.RunUpdate, bool) {
		if n == 1 {
			return []wire.RunUpdate{{Line: "wisp: wrote one", Stream: wire.StreamErr}}, false
		}
		return []wire.RunUpdate{{Line: "wisp: wrote two", Stream: wire.StreamErr}, {End: &wire.End{}}}, false
	}}
	c := clientOf(t, f)
	var err error
	_, stderr := captured(t, func() { _, err = runThroughWispd(context.Background(), c, fakeStart, runCommand()) })
	if err != nil || stderr != "wisp: wrote one\nwisp: wrote two\n" {
		t.Errorf("err = %v, stderr %q; want both lines and the end", err, stderr)
	}
	if watches, _ := f.counts(); watches != 2 {
		t.Errorf("%d watches, want 2", watches)
	}
}

// A line that ended at a \r alone ends at a \r again, so the terminal
// draws the next over it.
func TestARedrawnLineEndsAtACarriageReturn(t *testing.T) {
	var out, errOut bytes.Buffer
	printLine(wire.RunUpdate{Line: "50%", Stream: wire.StreamErr, Redraw: true}, &out, &errOut)
	printLine(wire.RunUpdate{Line: "done", Stream: wire.StreamErr}, &out, &errOut)
	if errOut.String() != "50%\rdone\n" || out.Len() != 0 {
		t.Errorf("stderr %q, stdout %q; want \"50%%\\rdone\\n\" on stderr", errOut.String(), out.String())
	}
}

// waitCancels waits until f has been asked to cancel n times.
func waitCancels(t *testing.T, f *fakeWispd, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for _, got := f.counts(); got < n; _, got = f.counts() {
		if time.Now().After(deadline) {
			t.Fatalf("wispd was asked to cancel %d times, want %d", got, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A first Ctrl-C while wispd restarts isn't lost: a cancel wispd doesn't
// answer is sent again until it does, and the Ctrl-C still counts once,
// so the next stops watching.
func TestACtrlCWhileWispdRestartsAsksAgainOnceItAnswers(t *testing.T) {
	sigs := signals(t)
	f := &fakeWispd{down: 2, watch: func(int) ([]wire.RunUpdate, bool) { return nil, true }}
	c := clientOf(t, f)
	var err error
	var stderr string
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, stderr = captured(t, func() { _, err = runThroughWispd(context.Background(), c, fakeStart, runCommand()) })
	}()
	sigs <- os.Interrupt
	waitCancels(t, f, 3)
	time.Sleep(3 * reconnectEvery)
	if _, cancels := f.counts(); cancels != 3 {
		t.Errorf("wispd was asked to cancel %d times, want 3: twice down, then once answered", cancels)
	}
	sigs <- os.Interrupt
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the second Ctrl-C didn't stop watching")
	}
	if err == nil || !strings.HasPrefix(err.Error(), "stopped watching") || strings.Contains(stderr, "couldn't cancel") {
		t.Errorf("err = %v, stderr %q; want it stopped watching, the cancel not given up", err, stderr)
	}
}

// A wispd that can't be reached again as this build (an upgrade put
// another build in its place) or at all (not installed, no launchd) ends
// the watch at once, saying the run goes on: no reconnect again, so no
// restart after restart.
func TestAWatchStopsWhenWispdCantBeThisBuild(t *testing.T) {
	stale := &client.StaleError{Skew: &client.SkewError{ClientBuild: "old", DaemonBuild: "new", ClientAPI: wire.API,
		DaemonMinAPI: wire.API, DaemonAPI: wire.API}, Program: "/bin/wisp", Self: "/bin/wisp"}
	for name, cause := range map[string]error{
		"stale":         errs.New(errs.Internal, "%w", stale),
		"not installed": errs.New(errs.Internal, "%w", explained{"wispd isn't installed", launchd.ErrNotInstalled}),
		"no launchctl":  errs.New(errs.Internal, "%w", explained{"wispd isn't running", launchd.ErrNoLaunchctl}),
	} {
		t.Run(name, func(t *testing.T) {
			signals(t)
			f := &fakeWispd{watch: func(int) ([]wire.RunUpdate, bool) { return nil, false }}
			c := clientOf(t, f)
			reconnects := 0
			reconnect = func(context.Context) (*client.Client, error) { reconnects++; return nil, cause }
			var err error
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = captured(t, func() { _, err = runThroughWispd(context.Background(), c, fakeStart, runCommand()) })
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the watch kept reconnecting")
			}
			if reconnects != 1 {
				t.Errorf("reconnected %d times, want once", reconnects)
			}
			if want := "; the run goes on: wisp workflow show rrrr1111"; err == nil || !strings.HasSuffix(err.Error(), want) ||
				!strings.Contains(err.Error(), cause.Error()) {
				t.Errorf("err = %v, want the cause, ending %q", err, want)
			}
		})
	}
}

// cancel of a parked run that wispd undoes keeps what stopped its watch:
// a second Ctrl-C stops watching though the run reads cancelled after.
func TestCancelThroughWispdKeepsTheSecondCtrlC(t *testing.T) {
	sigs := signals(t)
	f := &fakeWispd{watch: func(int) ([]wire.RunUpdate, bool) { return nil, true },
		run: func() wire.Run { return wire.Run{ID: started.ID, DisplayID: started.DisplayID, State: "cancelled"} }}
	c := clientOf(t, f)
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = captured(t, func() {
			err = actInWispd(context.Background(), c, "cancel", wire.Run{ID: started.ID, DisplayID: started.DisplayID}, false)
		})
	}()
	waitCancels(t, f, 1)
	deadline := time.Now().Add(5 * time.Second)
	for watches, _ := f.counts(); watches == 0; watches, _ = f.counts() {
		if time.Now().After(deadline) {
			t.Fatal("cancel didn't watch the run")
		}
		time.Sleep(10 * time.Millisecond)
	}
	sigs <- os.Interrupt
	sigs <- os.Interrupt
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the second Ctrl-C didn't stop watching")
	}
	if err == nil || err.Error() != "stopped watching; the run goes on: wisp workflow show rrrr1111" {
		t.Errorf("err = %v, want it stopped watching", err)
	}
}
