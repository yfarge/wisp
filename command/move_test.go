package command

import "testing"

// A move from ws's state folder that fails must not leave wisp running
// on a new, empty database, with the old one never moved.
func TestAFailedMoveFromWsStopsWispBeforeItMakesAnEmptyDatabase(t *testing.T) {
	s := newSandbox(t, "")
	s.write("state/ws/ws.db", "not a database")
	s.write("state/ws/logs/setup-1.log", "a log")

	out, err := s.wisp(s.home, "list")
	if err == nil {
		t.Errorf("wisp list succeeded:\n%s", out)
	}
	if exists(s.path("state/wisp/wisp.db")) {
		t.Error("wisp made an empty database in place of the one it couldn't move")
	}
	if !exists(s.path("state/ws/ws.db")) || !exists(s.path("state/ws/logs/setup-1.log")) {
		t.Error("the old state isn't where it was")
	}
}
