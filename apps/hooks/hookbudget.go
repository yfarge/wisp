//go:build !wisptest

package hooks

import (
	"time"

	"wisp/lib/client"
)

// hookBudget is how long a hook waits for wispd: client.HookBudget. This
// build ignores WISP_TEST_HOOK_BUDGET.
func hookBudget() time.Duration { return client.HookBudget }

// routerBudget is how long the router (wisp _hook) waits for wispd's
// answer, and how long a SessionStart with Claude's env file waits for
// wispd to take it and to give Claude's token: client.RouterBudget. This
// build ignores WISP_TEST_HOOK_BUDGET.
func routerBudget() time.Duration { return client.RouterBudget }
