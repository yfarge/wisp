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
