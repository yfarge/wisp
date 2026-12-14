package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/sqlite"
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
// one is given to watch (nil for none), which wispd's watches from a
// goroutine of its own (Watcher): if the agent exits within a few
// seconds, the pane gets a fresh agent and its record is marked failed
// (ResumeFailed), so a crash never loops. ctx's run gives the PATH a
// line's program is looked for on.
func Starts(ctx context.Context, starts []ToStart, exe string, send func(tmuxPane, line string) error, watch func(ToStart)) Started {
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
			if watch != nil {
				watch(s)
			}
		} else {
			out.Fresh = append(out.Fresh, s.Reason)
		}
	}
	return out
}

// Watcher watches an agent Starts resumed, in the run ctx carries. wispd's
// watches each from a goroutine of its own, which ends with wispd: a
// restart forgets the watch.
type Watcher func(ctx context.Context, s ToStart)

// For is w for the agents Starts starts in ctx: nil, watching none, for a
// nil w.
func (w Watcher) For(ctx context.Context) func(ToStart) {
	if w == nil {
		return nil
	}
	return func(s ToStart) { w(ctx, s) }
}

// ResumeFailed is what follows a resume of the agent s that failed
// (claude.WatchResumed): its pane's restore is marked failed, unless its
// agent was recorded again since, which means the resume worked, and the
// pane starts fresh with s.Fresh, when it has one, typed with send
// through exe (claude.StartCommand), as ctx's run would.
func ResumeFailed(ctx context.Context, st *sqlite.Store, exe string, send func(tmuxPane, line string) error, s ToStart) error {
	if r, err := GetResume(st, pane.ID(s.PaneID)); err != nil || r.RestoreState != RestoreTried {
		return err // recorded again since: the resume worked
	}
	var errs []error
	if err := MarkRestore(st, pane.ID(s.PaneID), RestoreFailed); err != nil {
		errs = append(errs, fmt.Errorf("marking the restore failed: %w", err))
	}
	if s.Fresh != "" {
		if err := send(s.TmuxPane, claude.StartCommand(ctx, s.Fresh, exe)); err != nil {
			errs = append(errs, fmt.Errorf("starting a fresh agent: %w", err))
		}
	}
	return errors.Join(errs...)
}
