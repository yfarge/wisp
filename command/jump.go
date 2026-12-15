package command

import (
	"wisp/lib/client"
	"wisp/lib/common/errs"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/tmux"
)

// RunJump is `wisp jump` (prefix + N): switch to the pane waiting longest,
// as wispd's queue has it (GET /v1/queue). When wispd doesn't answer it
// says so, kicks launchd, and fails.
// It's the user's: prefix + N runs it without an agent's variables
// (actor.WithoutAgentVars), so a tmux server started under an agent
// doesn't make it an agent's.
func RunJump(args []string) error {
	if err := policycheck.CheckActor(localCaller(), "pane", "jump", policycheck.Facts{}); err != nil {
		return err
	}
	p, err := client.DefaultPaths()
	if err != nil {
		return err
	}
	q, err := p.ReadQueue(client.CommandBudget)
	if client.Missed(err) {
		return errs.New(errs.Internal, "wispd isn't answering")
	}
	if err != nil {
		return err
	}
	if len(q.Waiting) == 0 {
		_ = tmux.ShowMessage("wisp: nothing is waiting on you") // cosmetic
		return nil
	}
	return goToPane(q.Waiting[0].Pane)
}
