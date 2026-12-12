package agent

import (
	"context"

	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/pane"
	"wisp/lib/gateway/sqlite"
)

// The services wisp's workflows call. Each checks the policy first, as the
// caller ctx carries (actor.With), and refuses with no caller
// (check.ErrNoCaller).

// MoveResumeDirsIn is MoveResumeDirs, in tx, as wisp migrate and wisp
// rename move the task taskID. It checks task/<why> on that task.
func MoveResumeDirsIn(ctx context.Context, tx sqlite.Tx, why check.Why, taskID qid.Qid, move func(cwd string, paneID pane.ID) string) error {
	if err := check.CheckWhy(ctx, why, string(taskID)); err != nil {
		return err
	}
	return MoveResumeDirs(tx, taskID, move)
}
