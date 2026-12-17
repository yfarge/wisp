package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/common/errs"
	"wisp/lib/gateway/process"
	"wisp/lib/testkit"
	"wisp/lib/wire"
)

// runningAddWispd is a wispd for wisp add's client: POST /v1/tasks/add answers
// the run started, with reply's lines and session, and records what it
// was sent; the watch answers the run's end, as fakeWispd's does.
type runningAddWispd struct {
	fakeWispd
	reply wire.Started
	mu    sync.Mutex
	sent  wire.AddTask
	// events are what happened, in order: "watched" when the watch
	// answered the end, "attach <session>" when the command attached.
	events []string
}

func (f *runningAddWispd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.URL.Path == wire.PathAddTask {
		f.mu.Lock()
		_ = json.NewDecoder(r.Body).Decode(&f.sent)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(f.reply)
		return
	}
	f.fakeWispd.ServeHTTP(w, r)
}

func (f *runningAddWispd) note(e string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
}

// addClient serves f, and gives a client of it; the command's attach is
// noted on f, never run.
func addClient(t *testing.T, f *runningAddWispd) *client.Client {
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
	f := &runningAddWispd{reply: wire.Started{ID: started.ID, DisplayID: started.DisplayID, Attach: "X"}}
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

	f = &runningAddWispd{reply: wire.Started{ID: started.ID, DisplayID: started.DisplayID}}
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
	f := &runningAddWispd{reply: wire.Started{NoRun: true, Lines: []wire.Line{{Text: "wisp: backend is already in X", Stream: wire.StreamOut}}}}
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
		cmd := testkit.RunSelf(t, "-test.run=^TestAWatchStartedUnderNohupIgnoresTheHangup$", "-test.count=1")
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

// refusingAddWispd is a wispd on a daemonFixture's socket for wisp add's
// tests. It answers its version as build, which POST /v1/restart makes
// this build, and refuses each add with refusal, keeping what each add
// sent and the build that answered it.
type refusingAddWispd struct {
	mu       sync.Mutex
	build    string
	refusal  wire.Error
	sent     []wire.AddTask
	answered []string
}

func (f *refusingAddWispd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == wire.PathHealth:
		_ = json.NewEncoder(w).Encode(wire.Health{OK: true})
	case r.URL.Path == wire.PathVersion:
		v := thisBuild(4242)
		v.Build = f.build
		w.Header().Set(wire.HeaderBuild, v.Build)
		_ = json.NewEncoder(w).Encode(v)
	case r.Method == http.MethodPost && r.URL.Path == wire.PathRestart:
		f.build = wire.ThisBuild()
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("{}\n"))
	case r.Method == http.MethodPost && r.URL.Path == wire.PathAddTask:
		var in wire.AddTask
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.sent = append(f.sent, in)
		f.answered = append(f.answered, f.build)
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(f.refusal)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// adds are what each add sent, and the build that answered it.
func (f *refusingAddWispd) adds() ([]wire.AddTask, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent), slices.Clone(f.answered)
}

// named is each add's name and repos, for a test's message.
func named(sent []wire.AddTask) []string {
	var out []string
	for _, in := range sent {
		out = append(out, fmt.Sprintf("%q %q", in.Name, in.Repos))
	}
	return out
}

// serveRefusingAdds serves w on the fixture's socket until the test ends.
func (f *daemonFixture) serveRefusingAdds(t *testing.T, w *refusingAddWispd) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.paths.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", f.paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: w}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
}

// badName is what wispd's add.Prepare says of the name a b.
const badName = "invalid name 'a b': must contain only alphanumeric characters, hyphens, and underscores"

// wisp add leaves the name to wispd: wisp add "a b" sends it, with no
// repos, and says wispd's refusal, an error main prints after "wisp: "
// and exits 1 for. With wispd not answering, it says that instead
// (Decision 22).
func TestABadNameIsWispdsToRefuse(t *testing.T) {
	f := newDaemonFixture(t, nil)
	w := &refusingAddWispd{build: wire.ThisBuild(), refusal: wire.Error{Code: string(errs.Usage), Message: badName}}
	f.serveRefusingAdds(t, w)
	signals(t)
	codeErr(t, RunAdd([]string{"a b"}), errs.Usage, badName)
	if sent, _ := w.adds(); len(sent) != 1 || sent[0].Name != "a b" || len(sent[0].Repos) != 0 {
		t.Errorf("wispd was sent %q, want one add of a b with no repos", named(sent))
	}

	newDaemonFixture(t, nil) // no wispd on the socket
	err := RunAdd([]string{"a b"})
	if want := "wispd isn't answering ("; err == nil || !strings.HasPrefix(err.Error(), want) || errs.CodeOf(err) != errs.Internal {
		t.Errorf("RunAdd with wispd down = %v, want an internal error starting %q", err, want)
	}
}

// With wispd not answering, wisp rename to a bad name, and wisp add with
// no --repos from a folder in no repo, say only that wispd isn't
// answering, an internal error main exits 1 for: wispd makes those checks
// (Decision 22).
func TestWithWispdDownARenameToABadNameOrAnAddOutsideARepoSaysOnlyThat(t *testing.T) {
	newDaemonFixture(t, nil) // no wispd on the socket
	signals(t)
	nowhere := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(nowhere)) // no repo around it
	t.Chdir(nowhere)
	const want = "wispd isn't answering ("
	for _, c := range []struct {
		name string
		err  error
	}{
		{"wisp rename feat-x \"a b\"", RunRename([]string{"feat-x", "a b"})},
		{"wisp add feat-x outside a repo", RunAdd([]string{"feat-x"})},
	} {
		if c.err == nil || !strings.HasPrefix(c.err.Error(), want) || errs.CodeOf(c.err) != errs.Internal {
			t.Errorf("%s with wispd down = %v, want an internal error starting %q", c.name, c.err, want)
		}
	}
}

// wisp add reads the brief's file before wispd checks the name, so a
// missing brief is the error, and wispd isn't asked (Decision 22).
func TestAddReadsTheBriefBeforeWispdChecksTheName(t *testing.T) {
	f := newDaemonFixture(t, nil)
	w := &refusingAddWispd{build: wire.ThisBuild(), refusal: wire.Error{Code: string(errs.Usage), Message: badName}}
	f.serveRefusingAdds(t, w)
	signals(t)
	missing := filepath.Join(t.TempDir(), "brief.md")
	err := RunAdd([]string{"a b", "--brief", missing})
	if want := "reading the brief: open " + missing + ": no such file or directory"; errs.CodeOf(err) != errs.Internal || err == nil || err.Error() != want {
		t.Errorf("RunAdd = %v, want the internal error %q", err, want)
	}
	if sent, _ := w.adds(); len(sent) != 0 {
		t.Errorf("wispd was sent %q, want nothing", named(sent))
	}
}

// On an upgrade, the new wisp add sends an add with no repos, which a
// wispd of the older build would refuse as the usage line. wisp add only
// asks a wispd of its own build: it restarts the older one first, as
// every command does (client.Ensure), so the add reaches the new build.
func TestAnAddWithNoReposAsksOnlyTheNewBuild(t *testing.T) {
	f := newDaemonFixture(t, nil)
	w := &refusingAddWispd{build: "oldbuild", refusal: wire.Error{Code: string(errs.Usage), Message: badName}}
	f.serveRefusingAdds(t, w)
	f.launchctl.Answer("print", loadedPrint(process.Self(), 4242), 0) // launchd runs this wisp
	signals(t)
	codeErr(t, RunAdd([]string{"a b"}), errs.Usage, badName)
	if sent, builds := w.adds(); len(sent) != 1 || len(sent[0].Repos) != 0 || builds[0] != wire.ThisBuild() {
		t.Errorf("wispd was sent %q, answered by %q; want one add with no repos, answered by this build", named(sent), builds)
	}
}
