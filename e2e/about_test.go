package e2e

import (
	"strings"
	"testing"

	"wisp/lib/common/actor"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
)

func TestAnAgentCanSetOnlyItsOwnTasksOutcome(t *testing.T) {
	s := newSandbox(t, testkit.AgentShell)
	s.Repo("backend")
	for _, n := range []string{"feat", "other"} {
		if out, err := s.Wisp(s.Path("src/backend"), "add", n, "--no-attach"); err != nil {
			t.Fatalf("wisp add %s: %v\n%s", n, err, out)
		}
	}
	agent := s.Pane("feat", "agent")

	if out, err := s.AsAgentIn(agent, s.Home, nil, "about", "feat", "Mine"); err != nil {
		t.Fatalf("the agent's wisp about on its own task: %v\n%s", err, out)
	}
	if got := s.aboutOf("feat"); got != "Mine" {
		t.Errorf("feat's about = %q, want Mine", got)
	}
	if got := s.events(eventlog.AboutSet, "feat", ""); len(got) != 1 || got[0].Actor.Kind != actor.Agent {
		t.Errorf("about_set events = %+v, want one by the agent", got)
	}
	out, err := s.AsAgentIn(agent, s.Home, nil, "about", "other", "Not mine")
	if err == nil || !strings.Contains(out, "agents can't") || !strings.Contains(out, "ask the user") {
		t.Errorf("an agent's wisp about on another task: err = %v, want a refusal\n%s", err, out)
	}
	if got := s.aboutOf("other"); got != "" {
		t.Errorf("other's about = %q, want unchanged", got)
	}
}

// wispd checks task/set-about as the caller, so an agent outside its
// scope is refused there, with the policy's text and the usual exit,
// whatever the command sent; the other task's line is left alone.
func TestAboutFromAnAgentOutsideItsScopeIsRefusedByWispd(t *testing.T) {
	s := newSandbox(t, testkit.AgentShell)
	s.Repo("backend")
	for _, n := range []string{"feat", "other"} {
		if out, err := s.Wisp(s.Path("src/backend"), "add", n, "--no-attach"); err != nil {
			t.Fatalf("wisp add %s: %v\n%s", n, err, out)
		}
	}
	agent := s.Pane("feat", "agent")
	for _, args := range [][]string{{"about", "other", "Not mine"}, {"about", "other", "--clear"}} {
		out, err := s.AsAgentIn(agent, s.Home, nil, args...)
		if err == nil || err.Error() != "exit status 1" || !strings.Contains(out, "agents can't set another task's outcome line") || !strings.Contains(out, "ask the user") {
			t.Errorf("an agent's wisp %v: err = %v, want a refusal by wispd\n%s", args, err, out)
		}
	}
	if got := s.aboutOf("other"); got != "" {
		t.Errorf("other's about = %q, want unchanged", got)
	}
	if got := s.events(eventlog.AboutSet, "other", ""); len(got) != 0 {
		t.Errorf("about_set events = %+v, want none", got)
	}
}

// aboutOf reads a task's outcome line from the sandbox's database.
func (s *sandbox) aboutOf(name string) string {
	s.T.Helper()
	st, err := sqlite.Open(s.Path("state/wisp/wisp.db"))
	if err != nil {
		s.T.Fatal(err)
	}
	defer st.Close()
	var about *string
	if err := st.DB.QueryRow("SELECT about FROM task WHERE name = ?", name).Scan(&about); err != nil {
		s.T.Fatal(err)
	}
	if about == nil {
		return ""
	}
	return *about
}
