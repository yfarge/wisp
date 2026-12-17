//go:build wisptest

package hooks

import (
	"os"
	"time"

	"wisp/lib/client"
)

// hookBudget is how long a hook waits for wispd: client.HookBudget. In a
// test build, WISP_TEST_HOOK_BUDGET (a duration) raises it, so a sandbox's
// hooks reach its wispd on a loaded machine (F5).
func hookBudget() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("WISP_TEST_HOOK_BUDGET")); err == nil && d > client.HookBudget {
		return d
	}
	return client.HookBudget
}

// routerBudget is how long the router (wisp _hook) waits for wispd's
// answer, and how long a SessionStart with Claude's env file waits for
// wispd to take it and to give Claude's token: client.RouterBudget. In a
// test build, WISP_TEST_HOOK_BUDGET raises it as it raises the hooks' (F5).
func routerBudget() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("WISP_TEST_HOOK_BUDGET")); err == nil && d > client.RouterBudget {
		return d
	}
	return client.RouterBudget
}
