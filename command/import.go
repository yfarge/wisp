package command

import (
	"wisp/lib/client"
	"wisp/lib/common/errs"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/wire"
)

const importUsage = "usage: wisp import [--dry-run]"

// RunImport asks wispd to import the old JSON records into wisp.db
// (POST /v1/import), and says what it did. wispd imports them as it
// starts; this previews them, or imports any that came since. It waits
// client.StartBudget, as wisp prune's plan does: the work grows with the
// records and the folders under worktree_dir.
func RunImport(args []string) error {
	dryRun := false
	for _, a := range args {
		switch a {
		case "--dry-run", "-n":
			dryRun = true
		default:
			return errs.UsageText(importUsage)
		}
	}
	if err := policycheck.CheckActor(caller(), "database", "import", policycheck.Facts{}); err != nil {
		return err
	}
	return askWispdWithin(client.StartBudget, wire.PathImport, wire.Import{DryRun: dryRun})
}
