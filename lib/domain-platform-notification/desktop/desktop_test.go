package desktop_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-notification/channel"
	"wisp/lib/domain-platform-notification/desktop"
	"wisp/lib/gateway/notify"
)

type recorder struct{ got []notify.Note }

func (r *recorder) Notify(_ context.Context, n notify.Note) error {
	r.got = append(r.got, n)
	return nil
}

func TestDesktopPassesTheNoteThrough(t *testing.T) {
	rec := &recorder{}

	err := desktop.New(rec).Deliver(context.Background(), channel.Note{Title: "feat", Message: "done", Pane: "%3", Mood: channel.MoodDone})

	if err != nil {
		t.Fatal(err)
	}
	want := []notify.Note{{Title: "feat", Message: "done", Pane: "%3", Mood: "done"}}
	if !reflect.DeepEqual(rec.got, want) {
		t.Errorf("notifier got %v, want %v", rec.got, want)
	}
}

// channel's moods are copies of the gateway's, since channel may not import
// it. They must stay equal, or a note shows the wrong face.
func TestChannelMoodsMatchTheGatewaysMoods(t *testing.T) {
	pairs := []struct{ name, channel, gateway string }{
		{"needs you", channel.MoodNeedsYou, notify.MoodNeedsYou},
		{"done", channel.MoodDone, notify.MoodDone},
		{"failed", channel.MoodFailed, notify.MoodFailed},
	}
	for _, p := range pairs {
		if p.channel != p.gateway {
			t.Errorf("%s: channel has %q, gateway has %q", p.name, p.channel, p.gateway)
		}
	}
}

// flaky fails while err is set, and records what it posts.
type flaky struct {
	got []notify.Note
	err error
}

func (f *flaky) Notify(ctx context.Context, n notify.Note) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.err != nil {
		return f.err
	}
	f.got = append(f.got, n)
	return nil
}

func requested(t *testing.T, n channel.Note, at time.Time) log.Envelope {
	t.Helper()
	raw, err := json.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	return log.Envelope{ID: "qid::event:x", Type: channel.Requested, Payload: raw, ProducedAt: at}
}

// The desktop consumer posts each notification.requested it reads. A note
// older than late is skipped: you'd get it long after the fact. Delivery
// is best effort: a failure is logged once, and never fails the consumer,
// so the next note is tried as usual.
func TestTheDesktopConsumerDeliversBestEffort(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	n := &flaky{}
	var logged []string
	c := desktop.New(n).Consumer(func() time.Time { return now }, 30*time.Second, func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	})
	if c.Name != "desktop" || len(c.Types) != 1 || c.Types[0] != channel.Requested || c.Deliver == nil || c.Handle != nil {
		t.Fatalf("consumer = %+v, want desktop, delivering notification.requested", c)
	}
	note := channel.Note{Title: "feat", Message: "done", Pane: "%3", Mood: channel.MoodDone}
	ctx := context.Background()

	if err := c.Deliver(ctx, requested(t, note, now.Add(-time.Second))); err != nil {
		t.Fatal(err)
	}
	if err := c.Deliver(ctx, requested(t, note, now.Add(-31*time.Second))); err != nil {
		t.Fatal(err)
	}
	if len(n.got) != 1 {
		t.Errorf("posted %v, want only the note not too late", n.got)
	}

	n.err = errors.New("osascript: boom")
	for range 2 {
		if err := c.Deliver(ctx, requested(t, note, now)); err != nil {
			t.Errorf("a failed post fails the consumer: %v", err)
		}
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "boom") {
		t.Errorf("logged %q, want the failure once", logged)
	}
	n.err = nil
	if err := c.Deliver(ctx, requested(t, note, now)); err != nil || len(n.got) != 2 {
		t.Errorf("after the failure, Deliver = %v and posted %d, want the next note posted", err, len(n.got))
	}
}

// Deliver hands its context to the notifier, so the dispatcher's timeout
// stops a post that hangs (7b.20 M3).
func TestTheDesktopConsumerPassesItsContextOn(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	n := &flaky{}
	var logged []string
	c := desktop.New(n).Consumer(func() time.Time { return now }, 30*time.Second, func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Deliver(ctx, requested(t, channel.Note{Title: "feat", Pane: "%3"}, now)); err != nil {
		t.Fatal(err)
	}
	if len(n.got) != 0 || len(logged) != 1 || !strings.Contains(logged[0], "context canceled") {
		t.Errorf("posted %v, logged %q; want nothing posted, the context's end logged", n.got, logged)
	}
}
