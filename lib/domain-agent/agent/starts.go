package agent

import (
	"context"
	"fmt"
	"time"

	"wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/process"
)

// batch is how many agents Starts starts at once; each takes a second or
// two of CPU to start.
const batch = 4

// ToStart is an agent to start once its session is built: its tmux pane and
// pane id, its plan, the command it starts fresh with if a resume fails,
// and why it starts fresh, for the summary.
type ToStart struct {
	TmuxPane, PaneID string
	Plan             snapshot.Plan
	Fresh            string
	Reason           string
}

// Started is what Starts did: how many agents it resumed, why each other
// started fresh, and what failed.
type Started struct {
	Resumed  int
	Fresh    []string
	Problems []string
}

// Starts starts agents batch at a time, typing each one's line
// (claude.StartCommand, through exe) into its pane with send. Each resumed
// one is watched by a detached `exe _watch-agent`: if it exits within a
// few seconds, the pane gets a fresh agent and its record is marked
// failed, so a crash never loops. ctx's run gives the PATH a line's
// program is looked for on, and the watcher's environment.
func Starts(ctx context.Context, starts []ToStart, exe string, send func(tmuxPane, line string) error) Started {
	var out Started
	for i, s := range starts {
		if i > 0 && i%batch == 0 {
			time.Sleep(2 * time.Second)
		}
		if err := send(s.TmuxPane, claude.StartCommand(ctx, s.Plan.Command, exe)); err != nil {
			out.Problems = append(out.Problems, fmt.Sprintf("starting the agent in %s: %v", s.TmuxPane, err))
			continue
		}
		if s.Plan.Kind == snapshot.Resume {
			out.Resumed++
			_ = process.SpawnDetached(ctx, []string{exe, "_watch-agent", s.PaneID, s.TmuxPane, s.Fresh}) // best effort
		} else {
			out.Fresh = append(out.Fresh, s.Reason)
		}
	}
	return out
}
