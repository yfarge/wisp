package channel_test

import (
	"errors"
	"reflect"
	"testing"

	"wisp/lib/domain-platform-notification/channel"
)

type recorder struct {
	got []channel.Note
	err error
}

func (r *recorder) Deliver(n channel.Note) error {
	r.got = append(r.got, n)
	return r.err
}

func TestRequestDeliversToEveryChannel(t *testing.T) {
	boom := errors.New("boom")
	failing := &recorder{err: boom}
	ok := &recorder{}
	note := channel.Note{Title: "feat", Message: "done", Pane: "%3", Mood: channel.MoodDone}

	err := channel.New(failing, ok).Request(note)

	want := []channel.Note{note}
	if !reflect.DeepEqual(failing.got, want) {
		t.Errorf("failing channel got %v, want %v", failing.got, want)
	}
	if !reflect.DeepEqual(ok.got, want) {
		t.Errorf("second channel got %v, want %v", ok.got, want)
	}
	if !errors.Is(err, boom) {
		t.Errorf("Request error = %v, want it to hold %v", err, boom)
	}
}
