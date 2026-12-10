package agent

import (
	"reflect"
	"strings"
	"testing"
	"time"

	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-session/snapshot"
)

func TestRestoreStart(t *testing.T) {
	allow := []string{"claude", "omp"}
	cmd := []string{"claude", "--resume", "S", "--model", "opus"}
	cases := []struct {
		name string
		rec  *Record
		want *snapshot.AgentStart
	}{
		{"no record", nil, nil},
		{"an empty command", &Record{}, nil},
		{"agent resumes in its directory", &Record{Command: cmd, Cwd: "/wt/sub"},
			&snapshot.AgentStart{Command: cmd, Cwd: "/wt/sub"}},
		{"transcript gone: fresh with its flags", &Record{Command: cmd, Cwd: "/wt", TranscriptGone: true},
			&snapshot.AgentStart{Command: []string{"claude", "--model", "opus"}, Cwd: "/wt", Fresh: true}},
		{"tried before: not again", &Record{Command: cmd, Cwd: "/wt", Tried: true},
			&snapshot.AgentStart{Command: []string{"claude", "--model", "opus"}, Cwd: "/wt", Fresh: true}},
		{"another pane has the conversation", &Record{Command: cmd, Cwd: "/wt", Duplicate: true},
			&snapshot.AgentStart{Command: []string{"claude", "--model", "opus"}, Cwd: "/wt", Fresh: true}},
		{"not on the allow list", &Record{Command: []string{"aider", "--restore"}, Cwd: "/wt"}, nil},
		{"allowed by its program's base name", &Record{Command: []string{"/Users/me/.local/bin/omp", "x"}},
			&snapshot.AgentStart{Command: []string{"/Users/me/.local/bin/omp", "x"}}},
	}
	for _, c := range cases {
		got := RestoreStart(c.rec, allow, claudeh.WithoutResume)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestOneConversationResumesInOnePane(t *testing.T) {
	now := time.Now()
	recs := []*Record{
		{PaneID: "a", SessionID: "S", Command: []string{"claude", "--resume", "S"}, Active: now.Add(-time.Hour)},
		{PaneID: "b", SessionID: "S", Command: []string{"claude", "--resume", "S"}, Active: now},
		{PaneID: "c", SessionID: "T", Command: []string{"claude", "--resume", "T"}, Active: now},
	}
	Dedupe(recs)
	if !recs[0].Duplicate || recs[1].Duplicate || recs[2].Duplicate {
		t.Errorf("duplicates = %v %v %v, want only the older pane on S", recs[0].Duplicate, recs[1].Duplicate, recs[2].Duplicate)
	}
	start := RestoreStart(recs[0], []string{"claude"}, claudeh.WithoutResume)
	if start == nil || !start.Fresh || strings.Contains(strings.Join(start.Command, " "), "--resume") {
		t.Errorf("the duplicate's start = %+v, want a fresh agent", start)
	}
	p := snapshot.PlanPane("claude", snapshot.Pane{Dir: "/wt", Command: "claude"}, start, "/wt", nil, func(string) bool { return true })
	if p.Kind != snapshot.Fresh || strings.Contains(p.Command, "--resume") {
		t.Errorf("the duplicate's plan = %+v, want a fresh agent", p)
	}
}

func TestLiveRecordKeepsTheConversation(t *testing.T) {
	now := time.Now()
	recs := []*Record{
		{PaneID: "a", SessionID: "S", Active: now},
		{PaneID: "b", SessionID: "S", Live: true, Active: now.Add(-time.Hour)},
	}
	Dedupe(recs)
	if !recs[0].Duplicate || recs[1].Duplicate {
		t.Errorf("duplicates = %v %v, want the live pane kept", recs[0].Duplicate, recs[1].Duplicate)
	}
}
