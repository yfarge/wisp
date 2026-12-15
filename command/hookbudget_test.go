//go:build !wisptest

package command

import (
	"testing"
	"time"

	"wisp/lib/client"
)

// A production build waits HookBudget for wispd, whatever
// WISP_TEST_HOOK_BUDGET says: only the test build reads it (F5).
func TestAProductionBuildIgnoresWISP_TEST_HOOK_BUDGET(t *testing.T) {
	t.Setenv("WISP_TEST_HOOK_BUDGET", "10s")
	if got := hookBudget(); got != 30*time.Millisecond {
		t.Errorf("hookBudget = %v, want 30ms", got)
	}
}

// The test build's WISP_TEST_HOOK_BUDGET raises the router's budget too;
// a production build reads only client.RouterBudget (F5).
func TestAProductionBuildIgnoresWISP_TEST_HOOK_BUDGETForTheRouter(t *testing.T) {
	t.Setenv("WISP_TEST_HOOK_BUDGET", "10s")
	if got := routerBudget(); got != client.RouterBudget {
		t.Errorf("routerBudget = %v, want %v", got, client.RouterBudget)
	}
}
