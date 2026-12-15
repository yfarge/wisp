package picker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"wisp/apps/picker/pick"
	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/common/errs"
	"wisp/lib/testkit"
	"wisp/lib/wire"
)

// taskItem is task feat-x with repos backend and frontend, as wispd
// gives it.
func taskItem() *wire.Task {
	it := &wire.Task{Name: "feat-x", Session: "feat-x"}
	for _, repo := range []string{"backend", "frontend"} {
		it.Repos = append(it.Repos, wire.TaskRepo{Repo: repo, Address: "feat-x/" + repo, Path: "/wt/feat-x/" + repo})
	}
	return it
}

func TestThePickerRemovesATaskWhole(t *testing.T) {
	if got, want := removeArgs(taskItem()), []string{"remove", "--allow-unpushed", "feat-x"}; !slices.Equal(got, want) {
		t.Errorf("task: %q, want %q", got, want)
	}
	// A record from the old layout is its own task, named repo/name: remove
	// finds it, and says to migrate it.
	old := &wire.Task{Name: "backend/feat", Session: "backend/feat", Repos: []wire.TaskRepo{{Repo: "backend", OldLayout: true}}}
	if got, want := removeArgs(old), []string{"remove", "--allow-unpushed", "backend/feat"}; !slices.Equal(got, want) {
		t.Errorf("old layout: %q, want %q", got, want)
	}
}

// s reruns setup for the repos whose setup wants it (runs.WantsRerun, in
// RepoRow.Setup.Rerun), or for every repo when none does.
func TestRerunAsksForTheReposThatWantIt(t *testing.T) {
	it := taskItem()
	it.Repos[1].Setup.Rerun = true
	if got, want := setupNames(it), []string{"feat-x/frontend"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := setupNames(taskItem()), []string{"feat-x/backend", "feat-x/frontend"}; !slices.Equal(got, want) {
		t.Errorf("with none wanting it: %q, want every repo, %q", got, want)
	}
}

// pickerSandbox has sessions A, A2 and B and the picker, _wisp, with a
// client attached to B. It returns the client's name.
func pickerSandbox(t *testing.T) (*sandbox, string) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.Sock)
	for _, name := range []string{"A", "A2", "B", pickSession} {
		s.Tmux("new-session", "-d", "-s", name)
	}
	s.Attach("B")
	return s, s.Tmux("list-clients", "-F", "#{client_name}")
}

func clientState(s *sandbox, client string) (session, last string) {
	out := s.Tmux("display-message", "-p", "-c", client, "#{client_session}\t#{client_last_session}")
	session, last, _ = strings.Cut(out, "\t")
	return session, last
}

// openPicker does what prefix + s does: from session, it records the
// opener and switches to the picker.
func openPicker(s *sandbox, client, from string) opener {
	s.Tmux("switch-client", "-c", client, "-t", "="+from)
	_, last := clientState(s, client)
	s.Tmux("switch-client", "-c", client, "-t", "="+pickSession)
	return opener{client: client, prev: from, last: last}
}

func TestEnterStillSwitchesAfterTheSessionYouCameFromIsGone(t *testing.T) {
	s, client := pickerSandbox(t)
	s.Tmux("switch-client", "-c", client, "-t", "=keep")
	o := openPicker(s, client, "A")    // keep before it
	s.Tmux("kill-session", "-t", "=A") // removed or archived in the picker

	if err := switchFrom(o, "B", "B"); err != nil {
		t.Fatal(err)
	}
	session, last := clientState(s, client)
	if session != "B" {
		t.Errorf("client is on %s, want B", session)
	}
	if last != "keep" {
		t.Errorf("went via %s, want keep, the one before A (A2 would be taking it for A)", last)
	}
}

func TestEnterOnTheSessionYouCameFromKeepsTheOneBefore(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A") // B before it

	if err := switchFrom(o, "A", "A"); err != nil {
		t.Fatal(err)
	}
	if session, last := clientState(s, client); session != "A" || last != "B" {
		t.Errorf("client on %s, last %s; want A, last B (never the picker)", session, last)
	}
}

func TestEscReturnsEvenWhenTheSessionBeforeIsGone(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A")
	s.Tmux("kill-session", "-t", "=B")

	if err := switchFrom(o, o.prev, o.prev); err != nil {
		t.Fatal(err)
	}
	if session, _ := clientState(s, client); session != "A" {
		t.Errorf("client is on %s, want A", session)
	}
}

func TestEscAfterRemovingTheSessionYouCameFromGoesToTheOneBefore(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A") // B before it
	s.Tmux("kill-session", "-t", "=A")
	// What prefix + s recorded.
	s.Tmux("set-option", "-g", "@ws_pick_client", o.client)
	s.Tmux("set-option", "-g", "@ws_pick_prev", o.prev)
	s.Tmux("set-option", "-g", "@ws_pick_last", o.last)

	if err := (&pickActions{serve: true}).Leave(); err != nil {
		t.Fatal(err)
	}
	if session, _ := clientState(s, client); session != "B" {
		t.Errorf("client is on %s, want B", session)
	}
}

// wisp remove doesn't ask git about a worktree that's gone, and nor does
// the picker.
func TestThePickerCanRemoveAWorktreeWhoseWorktreeIsGone(t *testing.T) {
	it := &wire.Task{Name: "gone", Repos: []wire.TaskRepo{{Repo: "backend", Path: filepath.Join(t.TempDir(), "gone"), Gone: true}}}
	if _, _, err := (&pickActions{}).Unsaved(it); err != nil {
		t.Errorf("Unsaved: %v", err)
	}
}

func TestEnterAfterRemovingTheSessionYouCameFromPassesThroughTheOneBefore(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A") // B before it
	s.Tmux("kill-session", "-t", "=A")

	if err := switchFrom(o, "A2", "A2"); err != nil {
		t.Fatal(err)
	}
	if session, last := clientState(s, client); session != "A2" || last != "B" {
		t.Errorf("client on %s, last %s; want A2, last B (never the picker)", session, last)
	}
}

func TestEnterOnAPaneThatClosedStaysInThePicker(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A")
	pane := s.Tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=A2:")
	s.Tmux("kill-pane", "-t", pane)

	if err := switchFrom(o, pane, "A2"); err == nil {
		t.Error("no error for a pane that's gone")
	}
	if session, _ := clientState(s, client); session != pickSession {
		t.Errorf("client is on %s, want the picker, which shows the error", session)
	}
}

// A client that came to the picker without prefix + s (tmux attach after
// the one that opened it detached) still leaves it.
func TestEnterWorksForAClientThatAttachedToThePicker(t *testing.T) {
	s, first := pickerSandbox(t)
	o := openPicker(s, first, "A")
	s.Tmux("detach-client", "-t", first)
	s.WaitFor("the first client gone", func() bool {
		out, _ := s.Try(s.Home, "tmux", "-L", s.Sock, "list-clients")
		return out == ""
	})
	s.Attach(pickSession)
	second := s.Tmux("list-clients", "-F", "#{client_name}")
	if second == first {
		o.client = "/dev/ttys-gone" // the new terminal got another tty
	}

	if err := switchFrom(o, "B", "B"); err != nil {
		t.Fatal(err)
	}
	if session, _ := clientState(s, second); session != "B" {
		t.Errorf("client is on %s, want B", session)
	}
}

// runFeed runs pickerFeed through c on clock (nil: the real one) until
// stop, or the test's end; out is its slot.
func runFeed(t *testing.T, c *client.Client, p client.Paths, kick func() error, clock client.Clock) (out chan pick.Feed, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	out = make(chan pick.Feed, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		pickerFeed(ctx, c, p, kick, clock, out)
	}()
	stop = func() { cancel(); <-done }
	t.Cleanup(stop)
	return out, stop
}

// feedWhere waits up to 10 s for a Feed that ok accepts, taking each
// before it from the slot.
func feedWhere(t *testing.T, out <-chan pick.Feed, what string, ok func(pick.Feed) bool) pick.Feed {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case f := <-out:
			if ok(f) {
				return f
			}
		case <-deadline:
			t.Fatalf("no Feed within 10 s: %s", what)
			return pick.Feed{}
		}
	}
}

func hasList(f pick.Feed) bool { return f.List != nil }

// waiting is the Feed in the slot, if there is one, taken from it.
func waiting(out <-chan pick.Feed) (pick.Feed, bool) {
	select {
	case f := <-out:
		return f, true
	default:
		return pick.Feed{}, false
	}
}

// listLines is the picker's frame without its bottom line: the rows and
// the detail pane.
func listLines(m *pick.Model) []string {
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	return lines[:len(lines)-1]
}

// pickerWithFirstList is the picker RunPick runs, given the first list
// wispd's watch brings, through c on the real clock; its feed then stops.
// Its clock is now.
func pickerWithFirstList(t *testing.T, c *client.Client, p client.Paths, now func() time.Time) *pick.Model {
	t.Helper()
	out, stop := runFeed(t, c, p, client.KickDetached, nil)
	m, _ := newPicker(false, now, out)
	f := feedWhere(t, out, "the first list", hasList)
	stop()
	m.Update(f)
	return m
}

// wireTask is a running task called name with one repo, as wispd sends it.
func wireTask(name string) wire.Task {
	return wire.Task{ID: "qid::task:" + name, Name: name, Session: name, Live: true, Attention: "idle",
		Repos: []wire.TaskRepo{{Repo: "backend", Name: name, Address: name + "/backend", Branch: name}}}
}

func watchSnapshot(epoch string, ts ...wire.Task) wire.WatchFrame {
	return wire.WatchFrame{Epoch: epoch, Snapshot: &wire.WatchState{Tasks: ts}}
}

// watchStub serves GET /v1/watch from build: the nth request (from 0)
// gets frames(n), and then the stream ends, unless hold says to keep it
// open until the test ends. It counts every request as "METHOD path".
type watchStub struct {
	build  string
	frames func(n int) (fs []wire.WatchFrame, hold bool)
	mu     sync.Mutex
	asked  []string
}

func (s *watchStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	n := len(s.asked)
	s.asked = append(s.asked, r.Method+" "+r.URL.Path)
	s.mu.Unlock()
	if r.URL.Path != wire.PathWatch {
		http.NotFound(w, r)
		return
	}
	w.Header().Set(wire.HeaderBuild, s.build)
	w.Header().Set("Content-Type", "application/x-ndjson")
	fs, hold := s.frames(n)
	clienttest.WriteFrames(w, fs...)
	if hold {
		<-r.Context().Done()
	}
}

func (s *watchStub) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

// serveWatch serves s on a socket of the test's, and gives a picker's
// client of it.
func serveWatch(t *testing.T, s *watchStub) (*client.Client, client.Paths) {
	t.Helper()
	if s.build == "" {
		s.build = wire.ThisBuild()
	}
	p := clienttest.Stub(t, s)
	return client.New(p.Socket, client.WithKind("picker")), p
}

// The picker's feed reads the tasks through wispd's watch: its first list
// is what GET /v1/tasks gives, with no kick. wispd's TestTheWatchSnapshotIsWhatAssembleMakesAtWispdsClock
// shows that list is what view.Assemble makes of the store.
func TestPickerWatchesThroughWispd(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.Sock)
	s.Repo("backend")
	for _, name := range []string{"a", "b"} {
		if out, err := s.Wisp(s.Path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add %s: %v\n%s", name, err, out)
		}
	}
	kicked := s.Launchctl.Kicked()
	p := client.PathsIn(s.Path("state/wisp"))
	c := client.New(p.Socket, client.WithKind("picker"))

	out, _ := runFeed(t, c, p, client.KickDetached, nil)
	first := feedWhere(t, out, "the first list", hasList)
	tasks, err := c.Tasks(context.Background(), client.ReadBudget)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(tasks.Tasks)
	if got, _ := json.Marshal(first.List.Items); len(tasks.Tasks) != 2 || string(got) != string(want) {
		t.Errorf("the picker's first list is\n%s\nwant GET /v1/tasks's\n%s", got, want)
	}
	if first.Problem != "" || first.List.Config != "" || first.Restart {
		t.Errorf("the first Feed says %+v besides its list, want nothing", first)
	}
	if n := s.Launchctl.Kicked() - kicked; n != 0 {
		t.Errorf("launchctl kickstart ran %d times, want none: wispd was up", n)
	}
}

// The picker reads wispd's watch once and nothing else: its ticks, F12
// and an action's end ask wispd nothing.
func TestThePickerNeverPollsWispd(t *testing.T) {
	stub := &watchStub{frames: func(int) ([]wire.WatchFrame, bool) {
		return []wire.WatchFrame{watchSnapshot("e1", wireTask("a"), wireTask("b"))}, true
	}}
	c, p := serveWatch(t, stub)
	clock := newFeedClock()
	out, stop := runFeed(t, c, p, func() error { return nil }, clock)
	opt := pickerOptions(true, clock.Now, out)
	opt.From = func() string { return "b" } // pickOpener would ask tmux
	acts := &recordedActions{}
	opt.Actions = acts
	m := pick.New(opt)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	batch, ok := m.Init()().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("Init gave %T, want a batch of the tick and the wait for the feed", batch)
	}
	fed := make(chan tea.Msg, 1)
	go func() { fed <- batch[1]() }()
	ticked := batch[0]()
	var first tea.Msg
	select {
	case first = <-fed:
	case <-time.After(10 * time.Second):
		t.Fatal("the wait for the feed gave nothing within 10 s")
	}
	if f, ok := first.(pick.Feed); !ok || f.List == nil {
		t.Fatalf("the wait for the feed gave %+v, want the first list", first)
	}
	m.Update(first)

	for range 30 {
		clock.advance(time.Second)
		m.Update(ticked)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyF12})
	if it := m.Selected(); it == nil || it.Name != "b" {
		t.Errorf("after F12, %+v is selected, want b", it)
	}
	_, archive := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if archive == nil {
		t.Fatal("a returned no command")
	}
	if _, cmd := m.Update(archive()); cmd != nil {
		t.Error("the archive's end returned a command")
	}
	stop() // before the stub closes, so its handler returns
	if got := stub.requests(); !slices.Equal(got, []string{"GET " + wire.PathWatch}) {
		t.Errorf("wispd was asked %q, want one GET %s", got, wire.PathWatch)
	}
	if !slices.Equal(acts.calls, []string{"archive b"}) {
		t.Errorf("actions ran %q, want the archive of b", acts.calls)
	}
}

// recordedActions are a picker's actions that only record their calls.
type recordedActions struct{ calls []string }

func (a *recordedActions) Start(it *wire.Task) error {
	a.calls = append(a.calls, "start "+it.Name)
	return nil
}
func (a *recordedActions) Switch(it *wire.Task, _ string) error {
	a.calls = append(a.calls, "switch "+it.Name)
	return nil
}
func (a *recordedActions) Leave() error { a.calls = append(a.calls, "leave"); return nil }
func (a *recordedActions) Remove(it *wire.Task) error {
	a.calls = append(a.calls, "remove "+it.Name)
	return nil
}
func (a *recordedActions) Archive(it *wire.Task) error {
	a.calls = append(a.calls, "archive "+it.Name)
	return nil
}
func (a *recordedActions) Rerun(it *wire.Task) error {
	a.calls = append(a.calls, "setup "+it.Name)
	return nil
}
func (a *recordedActions) Create(from *wire.Task, name string) error {
	a.calls = append(a.calls, "create "+name)
	return nil
}
func (a *recordedActions) Unsaved(*wire.Task) (int, int, error) { return 0, 0, nil }

// The slot keeps one Feed, the latest, merged with the one it replaces:
// the newer list, the newer problem unless the newer says only Restart,
// and Restart from either.
func TestTheFeedKeepsOnlyTheLatest(t *testing.T) {
	list := func(names ...string) *pick.List {
		l := &pick.List{}
		for _, n := range names {
			l.Items = append(l.Items, wire.Task{Name: n})
		}
		return l
	}
	for name, tc := range map[string]struct {
		sent []pick.Feed
		want pick.Feed
	}{
		"three lists": {[]pick.Feed{{List: list("a")}, {List: list("b")}, {List: list("c")}}, pick.Feed{List: list("c")}},
		"a list, then a problem": {[]pick.Feed{{List: list("a")}, {Problem: "wispd isn't answering; trying again"}},
			pick.Feed{List: list("a"), Problem: "wispd isn't answering; trying again"}},
		"a list with a problem, then a list without": {[]pick.Feed{{List: list("a"), Problem: "wispd: locked"}, {List: list("b")}},
			pick.Feed{List: list("b")}},
		"a list, then Restart": {[]pick.Feed{{List: list("a"), Problem: "wispd: locked"}, {Restart: true}},
			pick.Feed{List: list("a"), Problem: "wispd: locked", Restart: true}},
	} {
		out := make(chan pick.Feed, 1)
		for _, f := range tc.sent {
			offer(out, f)
		}
		got, _ := waiting(out)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: the slot holds %+v, want %+v", name, got, tc.want)
		}
		if _, more := waiting(out); more {
			t.Errorf("%s: the slot held more than one Feed", name)
		}
	}

	// End to end: a snapshot and two changes come before the model reads;
	// the stream stops and the next attempt gets a 503. The slot holds the
	// third list, and no problem within the 2 s.
	ch := func(seq uint64, name string) wire.WatchFrame {
		return wire.WatchFrame{Epoch: "e1", Seq: seq, Change: &wire.WatchChange{Tasks: []wire.Task{wireTask(name)}, Order: []string{"qid::task:" + name}, Gone: []string{"qid::task:a"}}}
	}
	clock := newFeedClock()
	var calls atomic.Int32
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.HeaderBuild, wire.ThisBuild())
		if calls.Add(1) > 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(wire.Error{Code: wire.CodeInternal, Message: "starting"})
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		second := ch(2, "c")
		second.Change.Gone = []string{"qid::task:b"}
		clienttest.WriteFrames(w, watchSnapshot("e1", wireTask("a")), ch(1, "b"), second,
			wire.WatchFrame{Epoch: "e1", Seq: 2, Stopping: "wispd stopped"})
	}))
	out, _ := runFeed(t, client.New(p.Socket, client.WithKind("picker")), p, func() error { return nil }, clock)
	clock.waitSleeping(t, 1)
	got, ok := waiting(out)
	if !ok || got.List == nil || len(got.List.Items) != 1 || got.List.Items[0].Name != "c" || got.Problem != "" || got.Restart {
		t.Errorf("once the feed sleeps, the slot holds %+v (%v), want the third list, c, and no problem", got, ok)
	}
}

// With wispd down, the feed says nothing for 2 s, then that wispd isn't
// answering; it kicks launchd at most once per 2 s; the model keeps its
// rows and selection. Its list comes from a running wispd first, whose
// feed stops before wispd does, so the new feed sees no stopping frame
// (F2).
func TestPickerShowsWispdDownAndKeepsItsRows(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.Sock)
	s.Repo("backend")
	for _, name := range []string{"a", "b"} {
		if out, err := s.Wisp(s.Path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add %s: %v\n%s", name, err, out)
		}
	}
	fake := s.Launchctl
	p := client.PathsIn(s.Path("state/wisp"))
	c := client.New(p.Socket, client.WithKind("picker"))
	at := time.Now() // one clock for both frames, so the ages match
	m := pickerWithFirstList(t, c, p, func() time.Time { return at })
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(".")}) // every task, whatever its section
	selected := m.Selected()
	if selected == nil || (selected.Name != "a" && selected.Name != "b") {
		t.Fatalf("the picker selected %+v, want a or b", selected)
	}
	name := selected.Name
	rows := listLines(m)
	if text := strings.Join(rows, "\n"); !strings.Contains(text, " a") || !strings.Contains(text, " b") {
		t.Fatalf("the picker's rows don't show a and b:\n%s", text)
	}

	calls, kicked := len(fake.Calls()), fake.Kicked()
	s.StopWispd()
	clock := newFeedClock()
	start := clock.Now()
	out, _ := runFeed(t, c, p, client.KickDetached, clock)
	var problem pick.Feed
	for {
		clock.waitSleeping(t, 1) // the attempt failed
		elapsed := clock.Now().Sub(start)
		if elapsed == 0 {
			// The fake launchctl numbers its calls by counting them: two at
			// once, milliseconds apart in real time, would share a number.
			fake.WaitCalls(calls + 1)
		}
		if f, ok := waiting(out); ok {
			if elapsed < 2*time.Second {
				t.Fatalf("at %v the feed sent %+v; want nothing for 2 s", elapsed, f)
			}
			problem = f
			break
		}
		if elapsed > 4*time.Second {
			t.Fatalf("no problem by %v", elapsed)
		}
		clock.advanceToNext(t)
	}
	if problem.Problem != "wispd isn't answering; trying again" || problem.List != nil || problem.Restart {
		t.Errorf("the feed sent %+v, want only that wispd isn't answering", problem)
	}
	m.Update(problem)
	frame := ansi.Strip(m.View())
	if !strings.Contains(frame, "wispd isn't answering; trying again") {
		t.Errorf("the picker doesn't say wispd isn't answering:\n%s", frame)
	}
	if it := m.Selected(); it == nil || it.Name != name {
		t.Errorf("the picker selected %+v with wispd down, want %s still", it, name)
	}
	if after := listLines(m); !slices.Equal(after, rows) {
		t.Errorf("with wispd down the rows are\n%s\nwant them as they were\n%s", strings.Join(after, "\n"), strings.Join(rows, "\n"))
	}
	if m.Restart() {
		t.Error("the picker restarts with wispd down")
	}
	// Attempts at 0, 0.1, 0.3, 0.7, 1.5 and 3.1 s: kicks at 0 and 3.1.
	fake.WaitCalls(calls + 2)
	if n := fake.Kicked() - kicked; n != 2 {
		t.Errorf("launchctl kickstart ran %d times in 3.1 s of fake time, want 2: one per 2 s", n)
	}
}

// wispd restarting under the picker: the rows and selection stay, and a
// wispd back within 2 s shows no problem; one back later shows that wispd
// is restarting until its list comes.
func TestThePickerRidesAWispdRestart(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.Sock)
	s.Repo("backend")
	for _, name := range []string{"a", "b"} {
		if out, err := s.Wisp(s.Path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add %s: %v\n%s", name, err, out)
		}
	}
	p := client.PathsIn(s.Path("state/wisp"))
	c := client.New(p.Socket, client.WithKind("picker"))
	pid := func() int {
		t.Helper()
		var v wire.Version
		if err := c.Do(context.Background(), client.CommandBudget, http.MethodGet, wire.PathVersion, nil, &v); err != nil {
			t.Fatal(err)
		}
		return v.PID
	}
	restart := func() {
		t.Helper()
		if err := c.Do(context.Background(), client.CommandBudget, http.MethodPost, wire.PathRestart, nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	clock := newFeedClock()
	out, _ := runFeed(t, c, p, client.KickDetached, clock)
	m, _ := newPicker(false, time.Now, out)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(feedWhere(t, out, "the first list", hasList))
	for range 2 {
		if it := m.Selected(); it != nil && it.Name == "b" {
			break
		}
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	if it := m.Selected(); it == nil || it.Name != "b" {
		t.Fatalf("the picker selected %+v, want b", it)
	}
	rows := rowNamesOf(m)
	if len(rows) != 2 || !slices.Contains(rows, "a") || !slices.Contains(rows, "b") {
		t.Fatalf("the picker's rows are %v, want a and b", rows)
	}
	// A list may come at any point (a change just before the stopping
	// frame, a late snapshot request): the picker takes it, and the test
	// asserts only on the problem, the rows and the selection.
	kept := func(when string) {
		t.Helper()
		if got := rowNamesOf(m); !slices.Equal(got, rows) {
			t.Errorf("%s the picker's rows are %v, want %v", when, got, rows)
		}
		if it := m.Selected(); it == nil || it.Name != "b" {
			t.Errorf("%s the picker selected %+v, want b still", when, it)
		}
	}

	// Back within 2 s.
	before := pid()
	start := clock.Now()
	restart()
	clock.waitSleeping(t, 1) // the stream ended, and the next attempt failed
	s.RestartWispd()
	if f, ok := waiting(out); ok {
		if f.Problem != "" {
			t.Fatalf("before the clock moved the feed sent problem %q; want none", f.Problem)
		}
		m.Update(f)
	}
	clock.advanceToNext(t)
	f := feedWhere(t, out, "the new wispd's list", hasList)
	if elapsed := clock.Now().Sub(start); elapsed >= 2*time.Second || f.Problem != "" {
		t.Errorf("at %v of fake time the list came with problem %q; want it within 2 s, with none", elapsed, f.Problem)
	}
	if after := pid(); after == before {
		t.Errorf("the list came from wispd pid %d, the one before the restart", after)
	}
	m.Update(f)
	kept("after the restart")

	// Back after 2 s.
	start = clock.Now()
	restart()
	var problem pick.Feed
	for {
		clock.waitSleeping(t, 1)
		if f, ok := waiting(out); ok {
			m.Update(f)
			if f.Problem != "" {
				problem = f
				break
			}
		}
		if clock.Now().Sub(start) > 4*time.Second {
			t.Fatal("no problem within 4 s of fake time")
		}
		clock.advanceToNext(t)
	}
	if elapsed := clock.Now().Sub(start); problem.Problem != "wispd is restarting; trying again" || elapsed < 2*time.Second {
		t.Errorf("at %v of fake time the feed's problem is %q; want, past 2 s, that wispd is restarting", elapsed, problem.Problem)
	}
	kept("with wispd restarting")
	if line := ansi.Strip(m.View()); !strings.Contains(line, "wispd is restarting; trying again") {
		t.Errorf("the picker doesn't say wispd is restarting:\n%s", line)
	}
	s.RestartWispd()
	clock.advanceToNext(t)
	f = feedWhere(t, out, "the new wispd's list", hasList)
	if f.Problem != "" {
		t.Errorf("the new wispd's list came with problem %q, want none", f.Problem)
	}
	m.Update(f)
	if frame := ansi.Strip(m.View()); strings.Contains(frame, "restarting") {
		t.Errorf("the list didn't clear the problem:\n%s", frame)
	}
	kept("after the second restart")
}

// rowNamesOf is the names of the picker's task rows, top to bottom, read
// from its frame: a row is a list line with one space, its icon and its
// name; section headers, outcome lines and the collapsed line aren't.
func rowNamesOf(m *pick.Model) []string {
	var out []string
	for _, line := range strings.Split(ansi.Strip(m.View()), "\n") {
		left, _, _ := strings.Cut(line, "│")
		f := strings.Fields(left)
		if !strings.HasPrefix(left, " ") || strings.HasPrefix(left, "  ") || len(f) < 2 ||
			utf8.RuneCountInString(f[0]) != 1 || strings.Contains(left, "more (. to show)") {
			continue
		}
		out = append(out, f[1])
	}
	return out
}

// The feed restarts the picker, to run the wisp on disk, once wispd's
// watch answers from another build: it sends Restart, with no list, and
// stops. A 426 does the same.
func TestPickerRestartsOnAnotherBuild(t *testing.T) {
	other := &watchStub{build: "another", frames: func(int) ([]wire.WatchFrame, bool) {
		return []wire.WatchFrame{watchSnapshot("e1", wireTask("a"))}, true
	}}
	c, p := serveWatch(t, other)
	var skewed atomic.Int32
	ps := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		skewed.Add(1)
		w.Header().Set(wire.HeaderBuild, "another")
		w.Header().Set(wire.HeaderAPI, strconv.Itoa(wire.API+1))
		w.Header().Set(wire.HeaderMinAPI, strconv.Itoa(wire.API+1))
		w.WriteHeader(http.StatusUpgradeRequired)
	}))
	for name, tc := range map[string]struct {
		c     *client.Client
		p     client.Paths
		asked func() int
	}{
		"another build": {c, p, func() int { return len(other.requests()) }},
		"a 426":         {client.New(ps.Socket, client.WithKind("picker")), ps, func() int { return int(skewed.Load()) }},
	} {
		out := make(chan pick.Feed, 1)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		pickerFeed(ctx, tc.c, tc.p, func() error { return nil }, newFeedClock(), out)
		if ctx.Err() != nil {
			t.Errorf("%s: the feed ran until its ctx ended; want it to stop", name)
		}
		cancel()
		if f, ok := waiting(out); !ok || !reflect.DeepEqual(f, pick.Feed{Restart: true}) {
			t.Errorf("%s: the feed sent %+v (%v), want only Restart", name, f, ok)
		}
		if _, more := waiting(out); more {
			t.Errorf("%s: the feed sent more than one Feed", name)
		}
		if n := tc.asked(); n != 1 {
			t.Errorf("%s: wispd was asked %d times, want once", name, n)
		}
	}
}

// A list whose read failed comes with wispd's error as its problem, and
// the change that clears it with none.
func TestAFailedReadIsTheProblem(t *testing.T) {
	locked, none := "reading tasks: database is locked", ""
	fixed := make(chan struct{})
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.HeaderBuild, wire.ThisBuild())
		w.Header().Set("Content-Type", "application/x-ndjson")
		order := []string{"qid::task:a"}
		clienttest.WriteFrames(w, watchSnapshot("e1", wireTask("a")),
			wire.WatchFrame{Epoch: "e1", Seq: 1, Change: &wire.WatchChange{Order: order, Error: &locked}})
		select {
		case <-fixed:
		case <-r.Context().Done():
			return
		}
		clienttest.WriteFrames(w, wire.WatchFrame{Epoch: "e1", Seq: 2, Change: &wire.WatchChange{Order: order, Error: &none}})
		<-r.Context().Done()
	}))
	out, _ := runFeed(t, client.New(p.Socket, client.WithKind("picker")), p, func() error { return nil }, newFeedClock())
	f := feedWhere(t, out, "the list with the read's error", func(f pick.Feed) bool { return f.Problem != "" })
	if f.List == nil || f.Problem != "wispd: reading tasks: database is locked" {
		t.Errorf("the feed sent %+v, want a list with the problem wispd: %s", f, locked)
	}
	close(fixed)
	f = feedWhere(t, out, "the list clearing it", hasList)
	if f.Problem != "" {
		t.Errorf("the change clearing the error came with problem %q, want none", f.Problem)
	}
}

// A start-over reconnects at once, with no sleep: the model gets the new
// snapshot's list, with no problem between.
func TestAStartOverReconnectsAtOnce(t *testing.T) {
	stub := &watchStub{frames: func(n int) ([]wire.WatchFrame, bool) {
		if n == 0 {
			return []wire.WatchFrame{watchSnapshot("e1", wireTask("a")), {Epoch: "e1", StartOver: "fell behind"}}, false
		}
		return []wire.WatchFrame{watchSnapshot("e1", wireTask("b"))}, true
	}}
	c, p := serveWatch(t, stub)
	clock := newFeedClock()
	out, stop := runFeed(t, c, p, func() error { return nil }, clock)
	f := feedWhere(t, out, "the second snapshot's list", func(f pick.Feed) bool {
		if f.Problem != "" {
			t.Errorf("the feed sent problem %q", f.Problem)
		}
		return f.List != nil && len(f.List.Items) == 1 && f.List.Items[0].Name == "b"
	})
	stop()
	if f.Problem != "" {
		t.Errorf("the second list came with problem %q", f.Problem)
	}
	if n := clock.began(); n != 0 {
		t.Errorf("the feed slept %d times before reconnecting, want none", n)
	}
	if got := stub.requests(); len(got) != 2 {
		t.Errorf("wispd was asked %q, want twice", got)
	}
}

// A config.toml wispd's config chore couldn't read reaches the picker's
// list, in doctor's words, and a fixed one clears it.
func TestABadConfigReachesThePicker(t *testing.T) {
	home := t.TempDir()
	w := testkit.DaemonIn(t, home)
	out, _ := runFeed(t, client.New(w.Socket, client.WithKind("picker")), w.Paths, client.KickDetached, nil)
	if f := feedWhere(t, out, "the first list", hasList); f.List.Config != "" {
		t.Fatalf("the first list's config error is %q, want none", f.List.Config)
	}
	chore := func() {
		t.Helper()
		if err := client.New(w.Socket).Do(context.Background(), client.CommandBudget, http.MethodPost, "/v1/test/chores/config", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(home, ".config", "wisp", "config.toml")
	writeFile(t, path, "tasks_dir = [\n")
	chore()
	f := feedWhere(t, out, "a list with the config's error", func(f pick.Feed) bool { return f.List != nil && f.List.Config != "" })
	var doc wire.Doctor
	if err := client.New(w.Socket).Do(context.Background(), client.CommandBudget, http.MethodGet, wire.PathDoctor, nil, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Config == nil || f.List.Config != doc.Config.Error || !strings.Contains(f.List.Config, "toml") {
		t.Errorf("the list's config error is %q; wisp doctor's is %+v", f.List.Config, doc.Config)
	}
	writeFile(t, path, "# fixed\n")
	chore()
	feedWhere(t, out, "a list with no config error", func(f pick.Feed) bool { return f.List != nil && f.List.Config == "" })
}

// writeFile writes content at path, making its folder, by a rename: a new
// inode, so the config chore reads it again whatever its mtime.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".new", []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}

// The picker's x refuses commits on a detached HEAD before asking, since
// no branch keeps them once the worktree goes.
func TestThePickerRefusesToRemoveCommitsOnADetachedHead(t *testing.T) {
	s := newSandbox(t, "")
	clone := s.Repo("backend")
	s.Run(clone, "git", "checkout", "-q", "--detach")
	s.Run(clone, "git", "commit", "-q", "--allow-empty", "-m", "on no branch")
	it := &wire.Task{Name: "feat", Repos: []wire.TaskRepo{{Repo: "backend", Path: clone}}}

	_, _, err := (&pickActions{}).Unsaved(it)
	var why pick.Refusal
	if !errors.As(err, &why) || !strings.Contains(string(why), "detached") {
		t.Errorf("Unsaved: %v, want a refusal for the detached HEAD", err)
	}
}

// recordOpener sets what prefix + s records.
func recordOpener(s *sandbox, o opener) {
	s.Tmux("set-option", "-g", "@ws_pick_client", o.client)
	s.Tmux("set-option", "-g", "@ws_pick_prev", o.prev)
	s.Tmux("set-option", "-g", "@ws_pick_last", o.last)
}

// With the session you came from and the one before it both gone, Enter
// passes through another session, so prefix + L never lands on the picker.
func TestEnterWithBothSessionsBeforeGoneStillKeepsThePickerOutOfLast(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A") // B before it
	s.Tmux("kill-session", "-t", "=A")
	s.Tmux("kill-session", "-t", "=B")

	if err := switchFrom(o, "A2", "A2"); err != nil {
		t.Fatal(err)
	}
	if session, last := clientState(s, client); session != "A2" || last == pickSession {
		t.Errorf("client on %s, last %s; want A2, and never the picker as last", session, last)
	}
}

// Esc with the session you came from and the one before it both gone
// goes to another session, and says so when there's none.
func TestEscWithBothSessionsBeforeGoneGoesToAnother(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A") // B before it
	recordOpener(s, o)
	s.Tmux("kill-session", "-t", "=A")
	s.Tmux("kill-session", "-t", "=B")

	if err := (&pickActions{serve: true}).Leave(); err != nil {
		t.Fatal(err)
	}
	if session, _ := clientState(s, client); session == pickSession {
		t.Error("Esc left the client in the picker")
	}

	s.Tmux("switch-client", "-c", client, "-t", "="+pickSession)
	s.Tmux("kill-session", "-t", "=A2")
	s.Tmux("kill-session", "-t", "=keep")
	if err := (&pickActions{serve: true}).Leave(); err == nil {
		t.Error("Esc with no other session: no error to show")
	}
}

// wisp jump (prefix + N) pressed while you're on the picker leaves it the
// way Enter does, so prefix + L goes back to where you opened the picker
// from, never to the picker.
func TestJumpFromThePickerKeepsThePickerOutOfLast(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "B")
	// What prefix + s records.
	s.Tmux("set-option", "-g", "@ws_pick_client", o.client)
	s.Tmux("set-option", "-g", "@ws_pick_prev", o.prev)
	s.Tmux("set-option", "-g", "@ws_pick_last", o.last)
	pane := s.Tmux("display-message", "-p", "-t", "=A:", "#{pane_id}")

	if err := goToPane(pane); err != nil {
		t.Fatal(err)
	}
	if session, last := clientState(s, client); session != "A" || last != "B" {
		t.Errorf("client on %s, last %s; want A, last B (never the picker)", session, last)
	}
}

// Off the picker, jump is a plain switch.
func TestJumpElsewhereSwitchesToThePane(t *testing.T) {
	s, client := pickerSandbox(t) // the client is on B
	pane := s.Tmux("display-message", "-p", "-t", "=A:", "#{pane_id}")

	if err := goToPane(pane); err != nil {
		t.Fatal(err)
	}
	if session, last := clientState(s, client); session != "A" || last != "B" {
		t.Errorf("client on %s, last %s; want A, last B", session, last)
	}
}

// A worktree deleted by hand after wisp made it shows as gone in wisp
// list, wisp info and the picker, which doesn't offer to start it.
func TestAWorktreeDeletedByHandShowsAsGone(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.Sock)
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "gone", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if out, err := s.Wisp(s.Home, "archive", "gone"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	if err := os.RemoveAll(s.Path("worktrees/gone/backend")); err != nil {
		t.Fatal(err)
	}

	if out, _ := s.Wisp(s.Home, "list", "--all"); !strings.Contains(out, "worktree gone") {
		t.Errorf("wisp list --all doesn't say the worktree is gone:\n%s", out)
	}
	if out, _ := s.Wisp(s.Home, "info", "gone"); !strings.Contains(out, "worktree missing") {
		t.Errorf("wisp info doesn't say the worktree is missing:\n%s", out)
	}
	if out, _ := s.Wisp(s.Home, "list", "--all", "--json"); !strings.Contains(out, `"missing": true`) {
		t.Errorf("wisp list --all --json doesn't say the worktree is missing:\n%s", out)
	}

	p := client.PathsIn(s.Path("state/wisp"))
	m := pickerWithFirstList(t, client.New(p.Socket, client.WithKind("picker")), p, time.Now)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(".")}) // it's archived
	if it := m.Selected(); it == nil || it.Name != "gone" {
		t.Fatalf("the picker selected %+v, want gone", it)
	}
	frame := ansi.Strip(m.View())
	for _, want := range []string{"worktree gone", "Its worktree is gone, so it can't start."} {
		if !strings.Contains(frame, want) {
			t.Errorf("the picker doesn't say %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "enter resume") {
		t.Errorf("the picker offers to resume a task whose worktree is gone:\n%s", frame)
	}
}

// wispd's tmux failing reaches the picker as a task read as not running:
// the picker never writes on stderr, its screen. The CLI's half, list and
// info, is TestListAndInfoLogATmuxErrorWhenVerboseAndThePickerDoesNot.
func TestThePickerWritesNothingOnStderrWhenWispdsTmuxFails(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.Sock)
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "a", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	// wispd's tmux fails: the sandbox's bin/ is first on its PATH.
	s.Write("bin/tmux", "#!/bin/sh\necho 'tmux broke' >&2\nexit 1\n")
	s.RestartWispd()

	p := client.PathsIn(s.Path("state/wisp"))
	var m *pick.Model
	stderr := stderrOf(t, func() {
		m = pickerWithFirstList(t, client.New(p.Socket, client.WithKind("picker")), p, time.Now)
	})
	if stderr != "" {
		t.Errorf("the picker wrote %q on stderr; want nothing", stderr)
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(".")}) // a has no session, as wispd reads it
	if it := m.Selected(); it == nil || it.Name != "a" || it.Live {
		t.Errorf("the picker selected %+v, want a, read as not running\n%s", it, ansi.Strip(m.View()))
	}
}

// Outside tmux the picker has nowhere to run. TMUX, WISP_TMUX_SOCKET and
// tmux itself are gone, so a picker that went on couldn't reach the
// developer's tmux server.
func TestPickOutsideTmuxIsUsage(t *testing.T) {
	isolatedState(t)
	t.Setenv("AI_AGENT", "")
	t.Setenv("TMUX", "")
	t.Setenv("WISP_TMUX_SOCKET", "")
	t.Setenv("PATH", t.TempDir())
	codeErr(t, RunPick(nil), errs.Usage, "wisp pick runs inside tmux (prefix + s once wisp tmux-init is in tmux.conf)")
}
