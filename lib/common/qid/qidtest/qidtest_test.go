package qidtest_test

import (
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
)

func TestQidtestID(t *testing.T) {
	id := qidtest.ID[qid.Pane](1)
	if want := "qid::pane:00000000-0000-7000-8000-000000000001"; string(id) != want {
		t.Fatalf("ID = %q, want %q", id, want)
	}
	if _, err := qid.ParseOf[qid.Pane](string(id)); err != nil {
		t.Errorf("does not parse: %v", err)
	}
	if got := id.DisplayID(); got != "aaaaaaab" {
		t.Errorf("DisplayID() = %q, want aaaaaaab", got)
	}
}
