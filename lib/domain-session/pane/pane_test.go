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

// The setup window's name is made and recognised in one place: setup
// opens it by SetupWindowName, and snapshots leave out what IsSetupWindow
// names.
func TestSetupWindowNamesAreRecognised(t *testing.T) {
	for _, name := range []string{SetupWindowName("backend", true), SetupWindowName("backend", false)} {
		if !IsSetupWindow(name) {
			t.Errorf("IsSetupWindow(%q) = false", name)
		}
	}
	if SetupWindowName("backend", true) != "backend:setup" || SetupWindowName("x", false) != "setup" {
		t.Errorf("names = %q, %q", SetupWindowName("backend", true), SetupWindowName("x", false))
	}
	for _, name := range []string{"terminal", "backend:terminal", "setups"} {
		if IsSetupWindow(name) {
			t.Errorf("IsSetupWindow(%q) = true", name)
		}
	}
}
