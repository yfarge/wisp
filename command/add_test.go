package command

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/wire"
)

// addWispd is a wispd for wisp add's client: POST /v1/tasks/add answers
// the run started, with reply's lines and session, and records what it
// was sent; the watch answers the run's end, as fakeWispd's does.
type addWispd struct {
	fakeWispd
	reply wire.Started
	mu    sync.Mutex
	sent  wire.AddTask
	// events are what happened, in order: "watched" when the watch
	// answered the end, "attach <session>" when the command attached.
	events []string
}

func (f *addWispd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.URL.Path == wire.PathAddTask {
		f.mu.Lock()
		_ = json.NewDecoder(r.Body).Decode(&f.sent)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(f.reply)
		return
	}
	f.fakeWispd.ServeHTTP(w, r)
}

func (f *addWispd) note(e string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
}

// addClient serves f, and gives a client of it; the command's attach is
// noted on f, never run.
func addClient(t *testing.T, f *addWispd) *client.Client {
	t.Helper()
	f.watch = func(int) ([]wire.RunUpdate, bool) {
		f.note("watched")
		return []wire.RunUpdate{{Line: "wisp: added", Stream: wire.StreamOut}, {End: &wire.End{}}}, false
	}
	p := clienttest.Stub(t, f)
	c := client.New(p.Socket)
	saved := attachTo
	attachTo = func(session string) error { f.note("attach " + session); return nil }
	t.Cleanup(func() { attachTo = saved })
	return c
}

// wisp add attaches to the task's session once its run has completed in
// wispd, as wisp add did once it ran the add itself: the client attaches,
// not wispd. With --no-attach it doesn't.
func TestAddAttachesAfterTheRun(t *testing.T) {
	f := &addWispd{reply: wire.Started{ID: started.ID, DisplayID: started.DisplayID, Attach: "X"}}
	c := addClient(t, f)
	signals(t)
	var err error
	stdout, _ := captured(t, func() { err = addThroughWispd(context.Background(), c, wire.AddTask{Name: "X"}) })
	if err != nil {
		t.Fatal(err)
	}
	if stdout != "wisp: added\n" {
		t.Errorf("stdout %q, want the run's line", stdout)
	}
	if want := []string{"watched", "attach X"}; !slices.Equal(f.events, want) {
		t.Errorf("events %q, want %q: the attach after the run", f.events, want)
	}

	f = &addWispd{reply: wire.Started{ID: started.ID, DisplayID: started.DisplayID}}
	c = addClient(t, f)
	captured(t, func() { err = addThroughWispd(context.Background(), c, wire.AddTask{Name: "X", NoAttach: true}) })
	if err != nil {
		t.Fatal(err)
	}
	if !f.sent.NoAttach {
		t.Error("wispd wasn't told --no-attach")
	}
	if want := []string{"watched"}; !slices.Equal(f.events, want) {
		t.Errorf("with --no-attach, events %q, want %q", f.events, want)
	}
}

// An add with nothing to run (the task's session runs, and its repos are
// in it) says wispd's lines, on their streams, and neither watches nor
// attaches, as before.
func TestAnAddWithNothingToRunSaysWispdsLines(t *testing.T) {
	f := &addWispd{reply: wire.Started{NoRun: true, Lines: []wire.Line{{Text: "wisp: backend is already in X", Stream: wire.StreamOut}}}}
	c := addClient(t, f)
	signals(t)
	var err error
	stdout, stderr := captured(t, func() { err = addThroughWispd(context.Background(), c, wire.AddTask{Name: "X"}) })
	if err != nil {
		t.Fatal(err)
	}
	if stdout != "wisp: backend is already in X\n" || stderr != "" {
		t.Errorf("stdout %q, stderr %q; want the line on stdout", stdout, stderr)
	}
	if len(f.events) != 0 {
		t.Errorf("events %q, want none", f.events)
	}
}

// A command started deaf to hangups (nohup), as an agent runs one that
// stops its own pane, stays deaf to them while it watches its run: the
// run's end, not the pane's, ends it.
//
// It runs in a child of its own, this test binary again: Go can't undo
// an ignore (signal.Reset puts SIG_IGN back), and every process a later
// test started would inherit it, deaf to the hangups those tests send.
func TestAWatchStartedUnderNohupIgnoresTheHangup(t *testing.T) {
	if os.Getenv("WISP_TEST_DEAF_TO_HANGUPS") == "" {
		ctx := context.Background()
		if deadline, ok := t.Deadline(); ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, deadline)
			defer cancel()
		}
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAWatchStartedUnderNohupIgnoresTheHangup$", "-test.count=1")
		cmd.Env = append(os.Environ(), "WISP_TEST_DEAF_TO_HANGUPS=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("the test, deaf to hangups: %v\n%s", err, out)
		}
		return
	}
	signal.Ignore(syscall.SIGHUP)
	ch := make(chan os.Signal, 1)
	stop := notifySignals(ch)
	defer stop()
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil { // this test's own process
		t.Fatal(err)
	}
	select {
	case sig := <-ch:
		t.Errorf("the watch got %v, want it ignored", sig)
	case <-time.After(200 * time.Millisecond):
	}
}
