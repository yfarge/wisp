package actor

import (
	"context"
	"reflect"
	"slices"
	"testing"
)

func TestScopeHas(t *testing.T) {
	s := Scope{Tasks: []string{"a", "b"}, Worktrees: []string{"w"}}
	if !s.HasTask("a") || !s.HasTask("b") {
		t.Errorf("%+v doesn't have task a and b", s)
	}
	if s.HasTask("c") {
		t.Errorf("%+v has task c", s)
	}
	if !s.HasWorktree("w") || s.HasWorktree("a") {
		t.Errorf("%+v: HasWorktree(w) = %v, HasWorktree(a) = %v; want true, false", s, s.HasWorktree("w"), s.HasWorktree("a"))
	}
	var zero Scope
	if zero.HasTask("a") || zero.HasTask("") || zero.HasWorktree("w") || zero.HasWorktree("") {
		t.Error("the zero Scope has something")
	}
}

func TestWithAndFrom(t *testing.T) {
	if a, ok := From(context.Background()); ok {
		t.Errorf("From(empty context) = %+v, true; want false", a)
	}
	want := Actor{Kind: Agent, Task: "t", TaskID: "qid::task:x", Pane: "p",
		Scope: Scope{Tasks: []string{"qid::task:x"}, Worktrees: []string{"w"}}}
	got, ok := From(With(context.Background(), want))
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("From(With(a)) = %+v, %v; want %+v, true", got, ok, want)
	}
}

// AgentVars holds the named variables, CLAUDECODE among them.
func TestAgentVarsHoldsTheNamedVariables(t *testing.T) {
	want := []string{EnvClaudeCode, EnvAIAgent, EnvToken}
	if got := AgentVars(); !slices.Equal(got, want) || want[0] != "CLAUDECODE" || want[1] != "AI_AGENT" || want[2] != "WISP_AGENT" {
		t.Errorf("AgentVars() = %v, want %v", got, want)
	}
}

// A decider runs on the first From only, and every later From gets its
// answer; With on top of it gives the actor With names.
func TestFromRunsADeciderOnceWhenAsked(t *testing.T) {
	runs := 0
	want := Actor{Kind: Agent, TaskID: "qid::task:x"}
	ctx := WithDecider(context.Background(), func() Actor { runs++; return want })
	if runs != 0 {
		t.Fatalf("WithDecider ran the decider %d times before anything asked", runs)
	}
	for range 3 {
		if got, ok := From(ctx); !ok || !reflect.DeepEqual(got, want) {
			t.Fatalf("From = %+v, %v; want %+v, true", got, ok, want)
		}
	}
	if runs != 1 {
		t.Errorf("the decider ran %d times, want once", runs)
	}
	user := Actor{Kind: User}
	if got, _ := From(With(ctx, user)); !reflect.DeepEqual(got, user) {
		t.Errorf("From(With(decider ctx, user)) = %+v, want %+v", got, user)
	}
}

func TestWithoutAgentVarsRunsTheLineWithoutThem(t *testing.T) {
	const want = "env -u CLAUDECODE -u AI_AGENT -u WISP_AGENT /bin/wisp jump"
	if got := WithoutAgentVars("/bin/wisp jump"); got != want {
		t.Errorf("WithoutAgentVars = %q, want %q", got, want)
	}
}
