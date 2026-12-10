package pane

import "testing"

func TestOfFollowsParentsToThePaneShell(t *testing.T) {
	parents := map[int]int{500: 400, 400: 300, 300: 1, 900: 1}
	panePids := map[int]string{300: "%3", 700: "%7"}
	if got := Of(500, parents, panePids); got != "%3" {
		t.Errorf("Of(500) = %q, want %%3", got)
	}
	if got := Of(900, parents, panePids); got != "" {
		t.Errorf("Of(900) = %q, want none", got)
	}
}
