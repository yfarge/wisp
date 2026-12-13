package chores

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-platform-events/consumer"
	"wisp/lib/domain-platform-notification/desktop"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/notify"
	"wisp/lib/domain-status/status"
	gwnotify "wisp/lib/gateway/notify"
	"wisp/lib/gateway/sqlite"
)

var (
	featID   = qidtest.ID[qid.Task](1)
	featPane = qidtest.ID[qid.Pane](1)
	t0       = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
)

// clock is a fake clock the tests move by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// notifier records the notes it posts, and fails while err is set.
type notifier struct {
	mu    sync.Mutex
	notes []gwnotify.Note
	err   error
}

func (n *notifier) Notify(_ context.Context, note gwnotify.Note) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err != nil {
		return n.err
	}
	n.notes = append(n.notes, note)
	return nil
}

func (n *notifier) failWith(err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.err = err
}

func (n *notifier) got() []gwnotify.Note {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]gwnotify.Note(nil), n.notes...)
}

// fixture is wispd's notes in a store holding task feat, whose session's
// tmux name is feat, and its pane %1, with an open agent: the status/notify
// and desktop consumers, posting to a recording notifier, and the notify
// chore, all on one fake clock.
type fixture struct {
	t     *testing.T
	st    *sqlite.Store
	clock *clock
	n     *notifier
	disp  *consumer.Dispatcher
	notes *Notify
	mu    sync.Mutex
	logs  []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fixture{t: t, st: st, clock: &clock{t: t0}, n: &notifier{}}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, 'feat', '/t/feat', ?)`, []any{string(featID), featID.DisplayID(), sqlite.Now()}},
		{`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'feat')`, []any{string(featID), string(featID)}},
	} {
		if _, err := st.DB.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := pane.Register(st, pane.Pane{ID: featPane, SessionID: featID.Qid(), TmuxPane: "%1", Window: "@1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(st, featPane, featID.Qid(), "claude", agent.SourceStartup, ""); err != nil {
		t.Fatal(err)
	}
	f.disp = consumer.NewDispatcher(st, []consumer.Consumer{
		notify.Consumer(),
		desktop.New(f.n).Consumer(f.clock.now, notify.Late, f.logf),
	}, f.clock.now, f.logf)
	if err := f.disp.PlaceNew(); err != nil {
		t.Fatal(err)
	}
	f.notes = &Notify{
		Store: st, Now: f.clock.now, Logf: f.logf,
		Look: func(string) (string, bool, error) { return "feat", false, nil }, // you look elsewhere
		Wake: func() {},
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("wispd's log:\n%s", strings.Join(f.logs, "\n"))
		}
	})
	return f
}

func (f *fixture) logf(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logs = append(f.logs, fmt.Sprintf(format, args...))
}

func (f *fixture) logged(s string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, l := range f.logs {
		if strings.Contains(l, s) {
			n++
		}
	}
	return n
}

// say sets %1's status as a hook does, as of at, asking for a note.
func (f *fixture) say(s status.Status, at time.Time) {
	f.t.Helper()
	if _, err := status.Set(f.st, status.Change{PaneID: featPane, Status: s, Agent: "claude", Source: status.SourceHook, Notify: true, At: at}); err != nil {
		f.t.Fatal(err)
	}
}

// at moves the clock to at, then runs what wispd runs: the consumers, the
// notify chore, and the consumers again for what it requested.
func (f *fixture) at(at time.Time) {
	f.t.Helper()
	f.clock.set(at)
	ctx := context.Background()
	f.disp.Pass(ctx)
	f.notes.Pass(ctx)
	f.disp.Pass(ctx)
}

// A needs you change is delivered once it has held for notify.Delay, not
// before, and once.
func TestANeedsYouChangeIsDeliveredAfterTheDelay(t *testing.T) {
	f := newFixture(t)
	f.say(status.NeedsYou, t0)

	f.at(t0.Add(1900 * time.Millisecond))
	if got := f.n.got(); len(got) != 0 {
		t.Fatalf("at 1.9 s: notes = %+v, want none yet", got)
	}
	f.at(t0.Add(2 * time.Second))
	want := gwnotify.Note{Title: "feat", Message: "needs you", Pane: "%1", Mood: gwnotify.MoodNeedsYou}
	if got := f.n.got(); len(got) != 1 || got[0] != want {
		t.Fatalf("at 2 s: notes = %+v, want %+v", got, want)
	}
	f.at(t0.Add(5 * time.Second))
	if got := f.n.got(); len(got) != 1 {
		t.Errorf("later: notes = %+v, want still one", got)
	}
}

// A status that changes back before the delay is up owes nothing: its
// note is dropped, as notify.Drop does when you look.
func TestAChangeBackWithinTheDelayDeliversNothing(t *testing.T) {
	f := newFixture(t)
	f.say(status.NeedsYou, t0)
	f.at(t0.Add(time.Second))
	f.say(status.Working, t0.Add(time.Second))

	f.at(t0.Add(2 * time.Second))
	f.at(t0.Add(4 * time.Second))
	if got := f.n.got(); len(got) != 0 {
		t.Errorf("notes = %+v, want none: it went back to working", got)
	}
	var pending int
	if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM pending_notification`).Scan(&pending); err != nil || pending != 0 {
		t.Errorf("pending notes = %d, %v; want none", pending, err)
	}
}

// A desktop that can't post is logged once and doesn't fail its consumer:
// the statuses still change, their notes are still scheduled and
// requested, and the next note is tried as any is, and posted once the
// desktop works again. No consumer is failing.
func TestADesktopFailureIsLoggedOnceDroppedAndBlocksNothing(t *testing.T) {
	f := newFixture(t)
	f.n.failWith(errors.New("osascript: no"))
	f.say(status.NeedsYou, t0)
	f.at(t0.Add(2 * time.Second))
	f.say(status.Working, t0.Add(3*time.Second))
	f.say(status.Done, t0.Add(4*time.Second))
	f.at(t0.Add(6 * time.Second))
	if got := f.n.got(); len(got) != 0 {
		t.Fatalf("notes = %+v, want none posted while the desktop fails", got)
	}
	if n := f.logged("osascript: no"); n != 1 {
		t.Errorf("the failure was logged %d times, want once", n)
	}
	if p, err := status.Get(f.st, featPane); err != nil || p.Status != status.Done {
		t.Errorf("status = %+v, %v; want done: a failing desktop holds up no status", p, err)
	}
	if got := f.disp.Failing(); len(got) != 0 {
		t.Errorf("Failing = %+v, want none: delivery is best effort", got)
	}
	var requested int
	if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM event WHERE type = 'notification.requested'`).Scan(&requested); err != nil || requested != 2 {
		t.Errorf("notification.requested = %d, %v; want both notes requested", requested, err)
	}

	f.n.failWith(nil)
	f.say(status.Working, t0.Add(7*time.Second))
	f.say(status.NeedsYou, t0.Add(8*time.Second))
	f.at(t0.Add(10 * time.Second))
	if got := f.n.got(); len(got) != 1 || got[0].Message != "needs you" {
		t.Errorf("notes = %+v, want the next one posted", got)
	}
}

// The status chore passes once at its start and then once per tick of its
// timer, every 5 s in wispd: nothing else runs it.
func TestTheStatusChoreRunsOncePerFiveSeconds(t *testing.T) {
	if StatusEvery != 5*time.Second || NotifyEvery != 250*time.Millisecond {
		t.Errorf("StatusEvery, NotifyEvery = %v, %v; want 5s, 250ms", StatusEvery, NotifyEvery)
	}
	tick := make(chan time.Time)
	passed := make(chan struct{}, 10)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		RunOn(ctx, tick, func(context.Context) { passed <- struct{}{} })
		close(done)
	}()
	wait := func(what string) {
		t.Helper()
		select {
		case <-passed:
		case <-time.After(5 * time.Second):
			t.Fatalf("no pass %s", what)
		}
	}
	wait("at the start")
	for i := range 3 {
		tick <- t0.Add(time.Duration(i+1) * StatusEvery)
		wait(fmt.Sprintf("on tick %d", i+1))
	}
	cancel()
	<-done
	if n := len(passed); n != 0 {
		t.Errorf("%d passes more than the ticks", n)
	}
}
