package qid

import (
	"strings"
	"testing"
	"time"
)

func TestRunQid(t *testing.T) {
	id := NewOf[Run](time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC))
	if !strings.HasPrefix(string(id), "qid::run:") {
		t.Errorf("NewOf[Run] = %q, want qid::run:…", id)
	}
	if _, err := ParseOf[Run](string(id)); err != nil {
		t.Errorf("ParseOf[Run](%q): %v", id, err)
	}
	if _, err := ParseOf[Task](string(id)); err == nil {
		t.Errorf("ParseOf[Task](%q) took a run id", id)
	}
	if n := len(id.DisplayID()); n != 8 {
		t.Errorf("DisplayID() = %q, want 8 characters", id.DisplayID())
	}
}

func TestEventQid(t *testing.T) {
	id := NewOf[Event](time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC))
	if !strings.HasPrefix(string(id), "qid::event:") {
		t.Errorf("NewOf[Event] = %q, want qid::event:…", id)
	}
	if _, err := ParseOf[Event](string(id)); err != nil {
		t.Errorf("ParseOf[Event](%q): %v", id, err)
	}
}

func TestSetupRunQid(t *testing.T) {
	id := NewOf[SetupRun](time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC))
	if !strings.HasPrefix(string(id), "qid::setup_run:") {
		t.Errorf("NewOf[SetupRun] = %q, want qid::setup_run:…", id)
	}
	if _, err := ParseOf[SetupRun](string(id)); err != nil {
		t.Errorf("ParseOf[SetupRun](%q): %v", id, err)
	}
	if _, err := ParseOf[Run](string(id)); err == nil {
		t.Errorf("ParseOf[Run](%q) took a setup run id", id)
	}
}
