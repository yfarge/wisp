package actor

import "testing"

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
