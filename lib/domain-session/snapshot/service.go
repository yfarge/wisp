package snapshot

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

// MoveDirsIn is MoveDirs, in tx, as wisp migrate and wisp rename move the
// task whose session is sessionID. It checks task/<why> on that task.
func MoveDirsIn(ctx context.Context, tx sqlite.Tx, why check.Why, sessionID qid.Qid, move func(dir string, agent bool) string,
	agentWindow func(window string) bool, window func(name string) string) (map[pane.ID]bool, error) {
	if err := check.CheckWhy(ctx, why, string(sessionID)); err != nil {
		return nil, err
	}
	return MoveDirs(tx, sessionID, move, agentWindow, window)
}
