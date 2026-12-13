package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"wisp/lib/wire"
)

// fakeWispd is a wispd for the client's tests: POST /v1/test/start
// answers the run started, its watch answers the updates given, and its
// cancel is counted.
type fakeWispd struct {
	mu      sync.Mutex
	watches int
	cancels int
	body    wire.RunCommand // the cancel's
	// watch answers the n-th watch (from 1); it holds the stream open
	// until the request ends when hold is set.
	watch func(n int) (us []wire.RunUpdate, hold bool)
}

const fakeStart = "/v1/test/start"

var started = wire.Started{ID: "qid::run:r", DisplayID: "rrrr1111"}

func (f *fakeWispd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == fakeStart:
		_ = json.NewEncoder(w).Encode(started)
	case r.Method == http.MethodPost && r.URL.Path == wire.RunAction(started.ID, wire.RunCancel):
		f.mu.Lock()
		f.cancels++
		_ = json.NewDecoder(r.Body).Decode(&f.body)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(wire.Run{})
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
	stdout, stderr := captured(t, func() { err = runThroughWispd(context.Background(), c, fakeStart, runCommand()) })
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
		_, _ = captured(t, func() { err = runThroughWispd(context.Background(), c, fakeStart, runCommand()) })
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

// SIGHUP or SIGTERM stops watching, saying nothing; the run goes on.
func TestHangUpStopsWatchingQuietly(t *testing.T) {
	sigs := signals(t)
	f := &fakeWispd{watch: func(int) ([]wire.RunUpdate, bool) { return nil, true }}
	c := clientOf(t, f)
	sigs <- syscall.SIGTERM
	var err error
	_, stderr := captured(t, func() { err = runThroughWispd(context.Background(), c, fakeStart, runCommand()) })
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
	_, stderr := captured(t, func() { err = runThroughWispd(context.Background(), c, fakeStart, runCommand()) })
	if err != nil || stderr != "wisp: wrote one\nwisp: wrote two\n" {
		t.Errorf("err = %v, stderr %q; want both lines and the end", err, stderr)
	}
	if watches, _ := f.counts(); watches != 2 {
		t.Errorf("%d watches, want 2", watches)
	}
}
