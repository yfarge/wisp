// Package hooks is wispd's glue for harness hooks: it applies a hook's
// envelope, posted to POST /v1/hooks/{harness} or replayed from the spool,
// once each, through domain-status/report. Claude's hooks, wisp's own
// pane commands (harness wisp) and the hook router's envelopes (harness
// router: its blocks, recorded as hook_blocked, and its own failures, as
// router_error) are hooks alike. A router's PreToolUse or PostToolUse,
// spooled when wispd didn't answer it, begins or ends a call in flight of
// any tool (report.ApplyToolCall), as one posted to POST /v1/router does
// (RouterCall); a router failure on a PreToolUse marks the agent unsure.
// It holds no hook logic of its own.
package hooks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/notify"
	"wisp/lib/domain-status/report"
	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// MaxAge is how old an envelope may be and still apply: the inbox keeps
// an id that long (turn.InboxKeep), so an older one can't be told from one
// applied.
const MaxAge = turn.InboxKeep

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
// transcript). After is never nil. A copy applied
// already answers nothing. An error that belongs to this envelope is
// logged and the envelope counts as applied; a wisp pane command's is its
// answer's Error too, for the command to report. Apply returns only an
// error that would fail any envelope (sqlite.Unavailable), or a harness it
// doesn't know. An envelope with no time is taken as of its arrival, and
// one from a clock ahead of wispd's as of now. Its age is from its own
// time, or its id's when it sent none, and the inbox keeps its id a week
// from then or from now, whichever is later: a copy replayed after the
// inbox forgot the id is always too old to apply.
func Apply(ctx context.Context, d Deps, env wire.HookEnvelope, req Request) (wire.HookAnswer, func(), error) {
	return apply(ctx, d, env, &req, func(name string, err error) { d.logf("hook %s: %v", name, err) })
}

// ApplyAll replays spooled envelopes, each in its own transaction and
// once: one whose id is in the inbox is skipped. A spooled hook has nobody
// to answer, so it gives no title answer and judges no tokens; a
// SessionStart keeps the pane's agent when the envelope names it. A
// spooled wisp pane seen older than a note's delay is dropped: where you
// looked then says nothing of where you look now. An error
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
	// Its age, and how long the inbox keeps its id, come from a time every
	// copy of it carries, before a missing or future At is set to now.
	born := bornAt(env, now)
	keep := later(now, born)
	switch {
	case env.Harness != "claude" && env.Harness != wire.HarnessWisp && env.Harness != wire.HarnessRouter:
		err = errs.New(errs.Usage, "wispd applies claude's, wisp's and the router's hooks, not %q's", env.Harness)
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
		if age := now.Sub(born); age > MaxAge {
			d.logf("dropping hook %s: it ran %s ago, longer than the inbox keeps an id", name, age.Round(time.Hour))
			return wire.HookAnswer{}, none, nil
		}
		if req == nil && env.Harness == wire.HarnessWisp && env.Event == wire.EventPaneSeen && now.Sub(env.At) > notify.Delay {
			d.logf("dropping hook %s: where you looked %s ago says nothing of where you look now", name, now.Sub(env.At).Round(time.Second))
			return wire.HookAnswer{}, none, nil
		}
		ans, res, applied, err = applyOne(ctx, d, env, req, keep)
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
	if cerr := claimOnly(d, env, keep); cerr != nil {
		return wire.HookAnswer{}, none, cerr
	}
	if req != nil {
		// The poster reports it, as it did when it applied it itself: a
		// Claude hook prints a status event's error to stderr, wisp pane
		// status and set-resume print theirs, and the router logs its own.
		return wire.HookAnswer{Error: &wire.Error{Code: string(errs.CodeOf(err)), Message: err.Error()}}, none, nil
	}
	return wire.HookAnswer{}, none, nil
}

// applyOne applies env in one transaction, its id claimed in the inbox
// with what it changed. applied is false when there was nothing to do: a
// copy applied already, or a pane it can't be sure is the hook's.
func applyOne(ctx context.Context, d Deps, env wire.HookEnvelope, req *Request, keep time.Time) (ans wire.HookAnswer, res report.Result, applied bool, err error) {
	run, err := d.applier(env, req)
	if err != nil {
		return ans, res, false, err
	}
	if done, err := turn.Applied(d.Store.DB, env.ID); err != nil || done {
		return ans, res, false, err
	}
	var p tmux.Pane
	switch {
	case env.Harness == wire.HarnessRouter:
		var lost bool
		p, lost = d.routerPane(env)
		if lost && env.Event == "PreToolUse" {
			// A call wispd can't tie to an agent ran unrecorded: every
			// open agent is unsure until its turn ends (7b.40 N1).
			if err := turn.UnsureAll(d.Store.DB, d.now()); err != nil {
				return ans, res, false, err
			}
		}
	case setupFinished(env):
		// A setup run's end names its run, not a pane: the run knows its
		// window.
	default:
		var dropped string
		if p, dropped, err = d.paneOf(env, req != nil); err != nil {
			return ans, res, false, err
		}
		if dropped != "" {
			d.logf("dropping hook %s: %s", nameOf(env), dropped)
			return ans, res, false, nil
		}
	}

	tx, err := d.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return ans, res, false, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if fresh, err := turn.Claim(tx, env.ID, env.Harness, keep); err != nil || !fresh {
		return ans, res, false, err
	}
	if ans, res, err = run(tx, p); err != nil {
		return ans, res, false, err
	}
	return ans, res, true, tx.Commit()
}

// applyFunc applies a decoded envelope to its pane in the caller's
// transaction.
type applyFunc func(tx *sql.Tx, p tmux.Pane) (wire.HookAnswer, report.Result, error)

// applier decodes env's payload, and gives what applies it: a Claude
// hook (report.ApplyHook), a wisp pane command (report.ApplyPane), or one
// of the router's events (report.ApplyRouter).
func (d Deps) applier(env wire.HookEnvelope, req *Request) (applyFunc, error) {
	if env.Harness == wire.HarnessRouter {
		if env.Event == "PreToolUse" || env.Event == "PostToolUse" {
			c, ok, err := toolCallOf(env.Event, env.Payload, env.At)
			if err != nil {
				return nil, errs.New(errs.Usage, "reading the router's spooled call: %v", err)
			}
			return func(tx *sql.Tx, p tmux.Pane) (wire.HookAnswer, report.Result, error) {
				if !ok {
					return wire.HookAnswer{}, report.Result{}, nil
				}
				return wire.HookAnswer{}, report.Result{}, report.ApplyToolCall(tx, p, c)
			}, nil
		}
		h, err := routerHook(env)
		if err != nil {
			return nil, err
		}
		return func(tx *sql.Tx, p tmux.Pane) (wire.HookAnswer, report.Result, error) {
			return wire.HookAnswer{}, report.Result{}, report.ApplyRouter(tx, p, h)
		}, nil
	}
	if setupFinished(env) {
		var in wire.SetupFinishedEvent
		if err := json.Unmarshal(env.Payload, &in); err != nil {
			return nil, errs.New(errs.Usage, "reading the setup run's end: %v", err)
		}
		id, err := qid.ParseOf[qid.SetupRun](in.Run)
		if err != nil {
			return nil, errs.New(errs.Usage, "reading the setup run's end: %v", err)
		}
		return func(tx *sql.Tx, _ tmux.Pane) (wire.HookAnswer, report.Result, error) {
			// The setup window's process is yours: wisp opens it without
			// an agent's variables.
			res, err := report.FinishSetup(tx, id, in.Exit, env.At, actor.Actor{Kind: actor.User}, d.Logf)
			if errors.Is(err, sql.ErrNoRows) || errs.CodeOf(err) == errs.NotFound {
				d.logf("dropping hook %s: %v", nameOf(env), err) // its worktree went meanwhile
				return wire.HookAnswer{}, report.Result{}, nil
			}
			return wire.HookAnswer{}, res, err
		}, nil
	}
	if env.Harness == wire.HarnessWisp {
		h, err := paneHook(env)
		if err != nil {
			return nil, err
		}
		return func(tx *sql.Tx, p tmux.Pane) (wire.HookAnswer, report.Result, error) {
			res, err := report.ApplyPane(tx, p, h, d.Logf)
			return wire.HookAnswer{}, res, err
		}, nil
	}
	var in claude.Input
	if err := json.Unmarshal(env.Payload, &in); err != nil {
		return nil, fmt.Errorf("reading the hook's input: %w", err)
	}
	h := report.Hook{Event: env.Event, Input: in, At: env.At, Posted: req != nil, Cwd: env.Cwd}
	if env.Owner != nil {
		h.Owner = &report.Owner{PID: env.Owner.PID, Started: env.Owner.Started, Args: env.Owner.Args}
	}
	return func(tx *sql.Tx, p tmux.Pane) (ans wire.HookAnswer, res report.Result, err error) {
		if req != nil {
			if h.Held, err = report.HeldBy(tx, req.Claim); err != nil {
				return ans, res, err
			}
		} else {
			h.Held = agent.ID(env.Agent) // only keeps the pane's agent while it is that one
		}
		if res, err = report.ApplyHook(tx, p, h, d.Logf); err != nil {
			return ans, res, err
		}
		ans.Stdout = res.Stdout
		if req != nil && res.Started != "" {
			dead, err := report.DeadTokens(tx, pane.ID(res.Pane.WsPane), req.Held)
			if err != nil {
				return ans, res, err
			}
			ans.Tokens = &wire.HeldVerdict{Dead: dead}
		}
		return ans, res, nil
	}, nil
}

// setupFinished reports whether env is a setup run's end its window
// spooled (wire.EventSetupFinished).
func setupFinished(env wire.HookEnvelope) bool {
	return env.Harness == wire.HarnessWisp && env.Event == wire.EventSetupFinished
}

// paneCommands are the wisp pane commands, by their envelope's event.
var paneCommands = map[string]string{
	wire.EventPaneRegister:  report.PaneRegister,
	wire.EventPaneSeen:      report.PaneSeen,
	wire.EventPaneStatus:    report.PaneStatus,
	wire.EventPaneSetResume: report.PaneSetResume,
}

// paneHook reads a wisp pane command's envelope.
func paneHook(env wire.HookEnvelope) (report.PaneHook, error) {
	cmd, ok := paneCommands[env.Event]
	if !ok {
		return report.PaneHook{}, errs.New(errs.Usage, "wispd applies no wisp event %q", env.Event)
	}
	var in wire.PaneHook
	if err := json.Unmarshal(env.Payload, &in); err != nil {
		return report.PaneHook{}, errs.New(errs.Usage, "reading the pane command: %v", err)
	}
	h := report.PaneHook{Command: cmd, At: env.At, Status: status.Status(in.Status), Reason: in.Reason, Agent: in.Agent,
		Resume: in.Command, Cwd: env.Cwd, Clear: in.Clear}
	if env.Owner != nil {
		h.Owner = &report.Owner{PID: env.Owner.PID, Started: env.Owner.Started, Args: env.Owner.Args}
	}
	return h, nil
}

// routerHook reads one of the router's blocks or failures.
func routerHook(env wire.HookEnvelope) (h report.RouterHook, err error) {
	switch env.Event {
	case wire.EventRouterBlocked:
		var in wire.RouterBlocked
		if err := json.Unmarshal(env.Payload, &in); err != nil {
			return h, errs.New(errs.Usage, "reading the router's block: %v", err)
		}
		h = report.RouterHook{At: env.At, Event: in.Event, Cwd: in.Cwd, Tool: in.Tool}
		for _, b := range in.Blocks {
			h.Blocks = append(h.Blocks, report.RouterBlock{Repo: b.Repo, Hook: b.Hook, Target: b.Target})
		}
		return h, nil
	case wire.EventRouterError:
		var in wire.RouterFailed
		if err := json.Unmarshal(env.Payload, &in); err != nil {
			return h, errs.New(errs.Usage, "reading the router's error: %v", err)
		}
		if in.Error == "" {
			in.Error = "the router failed and gave no reason"
		}
		return report.RouterHook{At: env.At, Event: in.Event, Cwd: in.Cwd, Error: in.Error}, nil
	}
	return h, errs.New(errs.Usage, "wispd applies no router event %q", env.Event)
}

// routerPane is the pane a router's envelope ran in, as paneOf reads a
// spooled hook's, posted or not: its event is recorded by the pane's
// agent only while wispd can be sure the pane is the one it ran in. It
// never tags a pane. With none, the event is recorded all the same. lost
// says wispd can't be sure whose the envelope is: it names no pane, its
// pane can't be read, or its tag changed. A pane of another tmux server
// is no agent's here, and isn't lost.
func (d Deps) routerPane(env wire.HookEnvelope) (p tmux.Pane, lost bool) {
	p, dropped, _ := d.paneOf(env, false) // only a posted hook's tagging fails
	if dropped == "" {
		return p, false
	}
	return tmux.Pane{}, p.Socket == "" || p.Socket == env.TmuxSocket
}

// claimOnly puts env's id in the inbox by itself, kept as of keep.
func claimOnly(d Deps, env wire.HookEnvelope, keep time.Time) error {
	tx, err := d.Store.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if _, err := turn.Claim(tx, env.ID, env.Harness, keep); err != nil {
		return err
	}
	return tx.Commit()
}

// bornAt is the time env is aged from: its At, or, for one that sent no
// time, when its id was made; now when it has neither. Every copy of the
// envelope gives the same, so a copy replayed after the inbox forgot its
// id is old enough to be dropped.
func bornAt(env wire.HookEnvelope, now time.Time) time.Time {
	if !env.At.IsZero() {
		return env.At
	}
	if made, ok := env.Made(); ok {
		return made
	}
	return now
}

// later is the later of a and b.
func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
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
