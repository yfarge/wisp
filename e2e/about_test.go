package e2e

import (
	"context"
	"slices"
	"strings"
	"testing"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
	"wisp/lib/wire"
)

func TestAboutSetsTheOutcomeAndRecordsIt(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	if out, err := s.Wisp(s.Home, "about", "feat", "Retire the exclusion"); err != nil {
		t.Fatalf("wisp about: %v\n%s", err, out)
	}
	if got := s.aboutOf("feat"); got != "Retire the exclusion" {
		t.Errorf("about = %q", got)
	}
	got := s.events(eventlog.AboutSet, "feat", "")
	if len(got) != 1 || got[0].Detail["about"] != "Retire the exclusion" || got[0].Actor.Kind != actor.User {
		t.Errorf("about_set events = %+v, want one by the user with the text", got)
	}

	// With one argument, it's the task you're in.
	if out, err := s.Wisp(s.Path("worktrees/feat/backend"), "about", "Second wording"); err != nil {
		t.Fatalf("wisp about from inside: %v\n%s", err, out)
	}
	if got := s.aboutOf("feat"); got != "Second wording" {
		t.Errorf("about = %q after setting from inside the task", got)
	}

	if out, err := s.Wisp(s.Home, "about", "feat", "--clear"); err != nil {
		t.Fatalf("wisp about --clear: %v\n%s", err, out)
	}
	if got := s.aboutOf("feat"); got != "" {
		t.Errorf("about = %q after --clear", got)
	}
	evs := s.events(eventlog.AboutSet, "feat", "")
	if len(evs) != 3 || evs[0].Detail["about"] != "" {
		t.Errorf("about_set events = %+v, want 3, the newest with an empty text", evs)
	}

	out, _ := s.Wisp(s.Home, "list", "--json")
	if !strings.Contains(out, `"about"`) {
		t.Errorf("wisp list --json has no about field:\n%s", out)
	}
	if out, err := s.Wisp(s.Path("src/backend"), "add", "other", "--about", "Do the thing", "--no-attach"); err != nil {
		t.Fatalf("wisp add --about: %v\n%s", err, out)
	}
	if got := s.aboutOf("other"); got != "Do the thing" {
		t.Errorf("wisp add --about set %q", got)
	}
	if out, _ := s.Wisp(s.Home, "list"); !strings.Contains(out, "Do the thing") {
		t.Errorf("wisp list doesn't show the outcome:\n%s", out)
	}
	if out, _ := s.Wisp(s.Home, "info", "other"); !strings.Contains(out, "Do the thing") {
		t.Errorf("wisp info doesn't show the outcome:\n%s", out)
	}
	tasks, err := client.New(s.Socket()).Tasks(context.Background(), client.ReadBudget)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(tasks.Tasks, func(it wire.Task) bool { return it.Name == "other" })
	if i < 0 || tasks.Tasks[i].Outcome != "Do the thing" || tasks.Tasks[i].Line != "Do the thing" {
		t.Errorf("the picker's tasks are %+v; want other's outcome and line Do the thing", tasks.Tasks)
	}
}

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
