package desktop_test

import (
	"reflect"
	"testing"

	"wisp/lib/domain-platform-notification/channel"
	"wisp/lib/domain-platform-notification/desktop"
	"wisp/lib/gateway/notify"
)

type recorder struct{ got []notify.Note }

func (r *recorder) Notify(n notify.Note) error {
	r.got = append(r.got, n)
	return nil
}

func TestDesktopPassesTheNoteThrough(t *testing.T) {
	rec := &recorder{}

	err := desktop.New(rec).Deliver(channel.Note{Title: "feat", Message: "done", Pane: "%3", Mood: channel.MoodDone})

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
