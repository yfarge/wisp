package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-status/report"
	"wisp/lib/wire"
)

// maxTimeout bounds a call's timeout as wispd reads it: past it, a
// time.Duration would overflow. A call in flight that long only restricts.
const maxTimeout = 365 * 24 * time.Hour

// RouterCall keeps the calls in flight as a call the router posted to
// POST /v1/router says (Decision 37): a PreToolUse of any tool begins it,
// its PostToolUse ends it (and marks it a background call when its job
// runs on), for the agent open in the router's tmux pane
// (tmuxPane on the server tmuxSocket, which the request named). It reads
// that one pane from tmux, and records nothing for a call with no pane, a
// pane of another server, or one outside a wisp task. A pane it can't
// read is an error, as is one from the store: it fails the router's call,
// which then asks you and reports its failure. A PreToolUse from a pane
// it can't read first marks every open agent unsure (turn.UnsureAll): the
// call runs unrecorded, and may be any agent's.
func (d Deps) RouterCall(ctx context.Context, event string, input json.RawMessage, tmuxPane, tmuxSocket string) error {
	if event != "PreToolUse" && event != "PostToolUse" {
		return nil
	}
	c, ok, err := toolCallOf(event, input, d.now())
	if err != nil {
		return errs.New(errs.Usage, "reading the call: %v", err)
	}
	if !ok || tmuxPane == "" || tmuxSocket == "" || d.Pane == nil {
		return nil
	}
	p, err := d.Pane(tmuxPane)
	if err != nil {
		// The call is no agent's wispd can name, and runs unrecorded:
		// every open agent is unsure until its turn ends (7b.40 N1).
		err = errs.New(errs.Internal, "reading pane %s: %v", tmuxPane, err)
		if event == "PreToolUse" {
			if uerr := turn.UnsureAll(d.Store.DB, d.now()); uerr != nil {
				err = errors.Join(err, uerr)
			}
		}
		return err
	}
	if p.Socket != tmuxSocket {
		return nil
	}
	tx, err := d.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if err := report.ApplyToolCall(tx, p, c); err != nil {
		return err
	}
	return tx.Commit()
}

// toolCallOf reads a tool call from what the router sent (a RouterCall's
// Input) or spooled (a wire.RouterToolCall), as of at: any tool's. ok is
// false for a PostToolUse with no tool_use_id to end a call by. A
// PreToolUse with none, or whose naming fields aren't what Claude sends,
// is an error: the router then asks you and reports its failure, which
// leaves the agent unsure (report.ApplyRouter). A timeout that isn't a
// positive number is Bash's longest default.
func toolCallOf(event string, payload []byte, at time.Time) (c report.ToolCall, ok bool, err error) {
	var in wire.RouterToolCall
	if err := json.Unmarshal(payload, &in); err != nil {
		return c, false, err
	}
	if in.ToolUseID == "" {
		if event == "PreToolUse" {
			return c, false, errors.New("the call has no tool_use_id")
		}
		return c, false, nil
	}
	c = report.ToolCall{Event: event, SessionID: in.SessionID, ToolUseID: in.ToolUseID, At: at, Subagent: in.AgentID,
		Fingerprint: in.Fingerprint, Background: in.Background}
	var ms float64
	if json.Unmarshal(in.ToolInput.Timeout, &ms) == nil && ms > 0 {
		c.Timeout = maxTimeout
		if ms < float64(maxTimeout/time.Millisecond) {
			c.Timeout = time.Duration(math.Ceil(ms)) * time.Millisecond
		}
	}
	return c, true, nil
}
