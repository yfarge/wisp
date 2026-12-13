// Package hooks is wispd's glue for harness hooks: it applies a hook's
// envelope, posted to POST /v1/hooks/{harness} or replayed from the spool,
// once each, through domain-status/report. It holds no hook logic of its
// own.
package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/report"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// MaxAge is how old an envelope may be and still apply: the inbox keeps
// an id that long, so an older one can't be told from one applied.
const MaxAge = 7 * 24 * time.Hour

// Deps are what applying a hook reads and starts.
type Deps struct {
	Store *sqlite.Store
	Now   func() time.Time
	Logf  func(format string, args ...any)
	// Pane reads a tmux pane of wispd's server, tags as tmux holds them.
	Pane func(target string) (tmux.Pane, error)
	// TagPane gives an untagged pane its @ws_pane unless it has one, and
	// returns the tag it holds.
	TagPane func(tmuxPane, id string) (string, error)
	// SetIcon sets a window's @ws_icon.
	SetIcon func(window, icon string) error
	// Notify starts the waker, which delivers the notes due.
	Notify func()
	// Wake tells the event consumers there are new events.
	Wake func()
}

// Request is what a posted hook's request says besides its envelope: the
// token it sent, and the tokens Claude's env file holds, by agent id and
// hash. Neither is stored or logged.
type Request struct {
	Claim agentcaller.TokenClaim
	Held  []agentcaller.HeldToken
}

// Apply applies a posted hook's envelope and gives the hook its answer,
// and after: what follows the answer (redrawing the icon, reading the
// transcript, starting the waker). After is never nil. A copy applied
// already answers nothing. An error that belongs to this envelope is
// logged and the envelope counts as applied; Apply returns only an error
// that would fail any envelope (sqlite.Unavailable), or a harness it
// doesn't know. An envelope with no time is taken as of its arrival, and
// one from a clock ahead of wispd's as of now.
func Apply(ctx context.Context, d Deps, env wire.HookEnvelope, req Request) (wire.HookAnswer, func(), error) {
	return apply(ctx, d, env, &req, func(name string, err error) { d.logf("hook %s: %v", name, err) })
}

// ApplyAll replays spooled envelopes, each in its own transaction and
// once: one whose id is in the inbox is skipped. A spooled hook has nobody
// to answer, so it gives no title answer and judges no tokens; a
// SessionStart keeps the pane's agent when the envelope names it. An error
// that belongs to one envelope, another harness's included, is logged,
// once for each distinct error in the call, and that envelope counts as
// applied. ApplyAll returns an error that would fail every envelope, so
// the spool keeps the batch.
func ApplyAll(ctx context.Context, d Deps, envs []wire.HookEnvelope) error {
	logged := map[string]bool{}
	logOnce := func(name string, err error) {
		if logged[err.Error()] {
			return
		}
		logged[err.Error()] = true
		d.logf("spooled hook %s, and any others in this replay that fail alike: %v", name, err)
	}
	for _, env := range envs {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, after, err := apply(ctx, d, env, nil, logOnce)
		if err != nil {
			return err
		}
		after()
	}
	return nil
}

// apply is Apply, or a replay when req is nil. failed logs an envelope's
// own error, with the envelope's name: its id, event and pane.
func apply(ctx context.Context, d Deps, env wire.HookEnvelope, req *Request, failed func(name string, err error)) (wire.HookAnswer, func(), error) {
	none := func() {}
	name := nameOf(env)
	var ans wire.HookAnswer
	var res report.Result
	var applied bool
	var err error
	now := d.now()
	switch {
	case env.Harness != "claude":
		err = errs.New(errs.Usage, "wispd applies claude's hooks, not %q's", env.Harness)
		if req != nil {
			return wire.HookAnswer{}, none, err // the route answers 400
		}
		// A spooled one is its own failure, below: it mustn't hold the
		// spool up.
	case env.At.IsZero():
		env.At = now // a hook that sent no time is taken as of its arrival
	case env.At.After(now):
		env.At = now // a clock that runs ahead mustn't freeze the pane's status
	}
	if err == nil {
		if age := now.Sub(env.At); age > MaxAge {
			d.logf("dropping hook %s: it ran %s ago, longer than the inbox keeps an id", name, age.Round(time.Hour))
			return wire.HookAnswer{}, none, nil
		}
		ans, res, applied, err = applyOne(ctx, d, env, req)
	}
	if err == nil {
		if applied && d.Wake != nil {
			d.Wake()
		}
		return ans, func() { d.after(res) }, nil
	}
	if sqlite.Unavailable(err) || ctx.Err() != nil {
		return wire.HookAnswer{}, none, err
	}
	failed(name, err)
	// It would fail every time: it counts as applied, so it doesn't hold
	// the spool up or come back.
	if cerr := claimOnly(d, env); cerr != nil {
		return wire.HookAnswer{}, none, cerr
	}
	return wire.HookAnswer{}, none, nil
}

// applyOne applies env in one transaction, its id claimed in the inbox
// with what it changed. applied is false when there was nothing to do: a
// copy applied already, or a pane it can't be sure is the hook's.
func applyOne(ctx context.Context, d Deps, env wire.HookEnvelope, req *Request) (ans wire.HookAnswer, res report.Result, applied bool, err error) {
	var in claude.Input
	if err := json.Unmarshal(env.Payload, &in); err != nil {
		return ans, res, false, fmt.Errorf("reading the hook's input: %w", err)
	}
	if done, err := turn.Applied(d.Store.DB, env.ID); err != nil || done {
		return ans, res, false, err
	}
	p, dropped, err := d.paneOf(env, req != nil)
	if err != nil {
		return ans, res, false, err
	}
	if dropped != "" {
		d.logf("dropping hook %s: %s", nameOf(env), dropped)
		return ans, res, false, nil
	}
	h := report.Hook{Event: env.Event, Input: in, At: env.At, Posted: req != nil, Cwd: env.Cwd}
	if env.Owner != nil {
		h.Owner = &report.Owner{PID: env.Owner.PID, Started: env.Owner.Started, Args: env.Owner.Args}
	}

	tx, err := d.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return ans, res, false, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if fresh, err := turn.Claim(tx, env.ID, env.Harness, d.now()); err != nil || !fresh {
		return ans, res, false, err
	}
	if req != nil {
		if h.Held, err = report.HeldBy(tx, req.Claim); err != nil {
			return ans, res, false, err
		}
	} else {
		h.Held = agent.ID(env.Agent) // only keeps the pane's agent while it is that one
	}
	if res, err = report.ApplyHook(tx, p, h, d.Logf); err != nil {
		return ans, res, false, err
	}
	ans.Stdout = res.Stdout
	if req != nil && res.Started != "" {
		dead, err := report.DeadTokens(tx, pane.ID(res.Pane.WsPane), req.Held)
		if err != nil {
			return ans, res, false, err
		}
		ans.Tokens = &wire.HeldVerdict{Dead: dead}
	}
	return ans, res, true, tx.Commit()
}

// claimOnly puts env's id in the inbox by itself.
func claimOnly(d Deps, env wire.HookEnvelope) error {
	tx, err := d.Store.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if _, err := turn.Claim(tx, env.ID, env.Harness, d.now()); err != nil {
		return err
	}
	return tx.Commit()
}

// paneOf reads the hook's tmux pane, or says why wispd can't be sure it
// is the one the hook ran in, and drops the hook. Pane ids mean something
// only on their tmux server, so the hook's server must be wispd's. tmux
// hands %N out again, so a spooled hook applies only while the pane holds
// the @ws_pane tag the hook read. A posted hook's pane is the one it read
// moments ago: an untagged pane in a wisp session is tagged here, as the
// hook would have.
func (d Deps) paneOf(env wire.HookEnvelope, posted bool) (p tmux.Pane, dropped string, err error) {
	if env.Pane == "" || env.TmuxSocket == "" {
		return p, "it names no tmux pane and server", nil
	}
	p, err = d.Pane(env.Pane)
	if err != nil {
		return p, fmt.Sprintf("its pane can't be read: %v", err), nil
	}
	if p.Socket != env.TmuxSocket {
		return p, "it ran on another tmux server", nil
	}
	if !posted {
		if env.WsPane == "" || p.WsPane != env.WsPane {
			return p, "its pane's wisp tag isn't the one it read", nil
		}
		return p, "", nil
	}
	if d.TagPane != nil {
		if p, err = report.Tag(p, d.TagPane); err != nil {
			return p, "", err
		}
	}
	return p, "", nil
}

// nameOf names an envelope in the log: its id, event and pane, never its
// payload.
func nameOf(env wire.HookEnvelope) string {
	return fmt.Sprintf("%s (%s in %s)", env.ID, env.Event, env.Pane)
}

// after is what follows a hook's answer.
func (d Deps) after(res report.Result) {
	report.After(d.Store, res, d.SetIcon, d.Logf)
	if res.Changed.Owed && d.Notify != nil {
		d.Notify()
	}
}

func (d Deps) now() time.Time {
	if d.Now == nil {
		return time.Now()
	}
	return d.Now()
}

func (d Deps) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	}
}
