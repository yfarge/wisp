//go:build !wisptest

package command

import (
	"time"

	"wisp/lib/client"
)

// hookBudget is how long a hook waits for wispd: client.HookBudget. This
// build ignores WISP_TEST_HOOK_BUDGET.
func hookBudget() time.Duration { return client.HookBudget }
