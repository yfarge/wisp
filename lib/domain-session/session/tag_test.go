package session

import (
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/gateway/tmux"
)

// A session's @ws_session holds its id, its task's qid, or the task's
// display id when it was set before migration 16. A display id that names
// no session is none.
func TestResolveTagReadsQidsAndOldDisplayIDs(t *testing.T) {
	st := testStore(t)
	if _, err := Create(st.DB, task1, "feat"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, tag string
		want      qid.Qid
	}{
		{"untagged", "", ""},
		{"a qid", string(task1), task1},
		{"a qid with no row", string(task2), task2},
		{"a display id", task1.DisplayID(), task1},
		{"a display id with no row", task2.DisplayID(), ""},
	} {
		got, err := ResolveTag(st.DB, c.tag)
		if err != nil || got != c.want {
			t.Errorf("%s: ResolveTag(%q) = %q, %v; want %q", c.name, c.tag, got, err, c.want)
		}
	}
}

// RunningOf finds the task's running session: the one tagged with its id
// under any name, else the one of its name, unless that one is tagged
// with another task. TagIfUntagged tags one found by its name, as made
// before sessions were tagged, and leaves a tagged one as it is.
func TestRunningOfAndTagIfUntagged(t *testing.T) {
	sandboxServer(t)
	t.Cleanup(func() { _ = tmux.KillServer() })
	if got := RunningOf(task1, "feat-x"); got != "" {
		t.Errorf("RunningOf with no server = %q, want none", got)
	}
	newSession(t, "feat-x", "agent")
	newSession(t, "feat-y", "agent")
	if err := tmux.SetSessionOption("feat-y", Tag, string(task1)); err != nil {
		t.Fatal(err)
	}
	if got := RunningOf(task2, "feat-y"); got != "" {
		t.Errorf("RunningOf a name another task's session has = %q, want none", got)
	}
	if got := RunningOf(task2, "feat-x"); got != "feat-x" {
		t.Errorf("RunningOf an untagged session of the name = %q, want feat-x", got)
	}
	if got := RunningOf(task1, "feat-x"); got != "feat-y" {
		t.Errorf("RunningOf the tagged session = %q, want feat-y, its own under another name", got)
	}

	if err := TagIfUntagged("feat-x", task1); err != nil {
		t.Fatal(err)
	}
	if got := TagOf("feat-x"); got != "" {
		t.Errorf("feat-x is tagged %q, want it left: task1's session is tagged already", got)
	}
	if err := TagIfUntagged("feat-x", task2); err != nil {
		t.Fatal(err)
	}
	if got := TagOf("feat-x"); got != string(task2) {
		t.Errorf("feat-x is tagged %q, want task2's id", got)
	}
	if !TagNames(TagOf("feat-x"), task2) || !TagNames(task2.DisplayID(), task2) || TagNames("", task2) || TagNames(string(task1), task2) {
		t.Error("TagNames doesn't tell a tag of the task, its display id from before migration 16, from none or another's")
	}
	if err := tmux.SetSessionOption("feat-x", Tag, task2.DisplayID()); err != nil {
		t.Fatal(err)
	}
	if got := RunningOf(task2, "feat-x"); got != "feat-x" {
		t.Errorf("RunningOf a session tagged with the task's display id = %q, want feat-x", got)
	}
}

// AnotherRuns says whether a terminal on the session name has another to
// switch to: with no server, none.
func TestAnotherRunsTellsASessionToSwitchTo(t *testing.T) {
	sandboxServer(t)
	t.Cleanup(func() { _ = tmux.KillServer() })
	if AnotherRuns("feat-x") {
		t.Error("AnotherRuns with no server = true")
	}
	newSession(t, "feat-x", "agent")
	if AnotherRuns("feat-x") {
		t.Error("AnotherRuns with feat-x alone = true")
	}
	newSession(t, "feat-y", "agent")
	if !AnotherRuns("feat-x") {
		t.Error("AnotherRuns with feat-y running too = false")
	}
}
