package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/domain-status/report"
	"wisp/lib/wire"
)

// maxTimeout bounds a call's timeout as wispd reads it: past it, a
// time.Duration would overflow. A call in flight that long only restricts.
const maxTimeout = 365 * 24 * time.Hour

// RouterCall keeps the calls in flight as a call the router posted to
// POST /v1/router says (Decision 37): a Bash PreToolUse begins it, its
// PostToolUse ends it, for the agent open in the router's tmux pane
// (tmuxPane on the server tmuxSocket, which the request named). It reads
// that one pane from tmux, and records nothing for a call with no pane, a
// pane of another server, or one outside a wisp task. A pane it can't
// read is an error, as is one from the store: it fails the router's call,
// which then asks you and spools it, so no Bash call runs unheard.
func (d Deps) RouterCall(ctx context.Context, event string, input json.RawMessage, tmuxPane, tmuxSocket string) error {
	c, ok, err := toolCallOf(event, input, d.now())
	if err != nil {
		return errs.New(errs.Usage, "reading the call: %v", err)
	}
	if !ok || tmuxPane == "" || tmuxSocket == "" || d.Pane == nil {
		return nil
	}
	p, err := d.Pane(tmuxPane)
	if err != nil {
		return errs.New(errs.Internal, "reading pane %s: %v", tmuxPane, err)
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

// toolCallOf reads a Bash call from what the router sent (a RouterCall's
// Input) or spooled (a wire.RouterToolCall), as of at; ok is false for
// another tool's, or one with no tool_use_id to end it by. What can't be
// read as Claude sends it restricts: a timeout that isn't a number is
// Bash's longest default, and a run_in_background that isn't false is a
// background call.
func toolCallOf(event string, payload []byte, at time.Time) (c report.ToolCall, ok bool, err error) {
	var tool struct {
		Name string `json:"tool_name"`
	}
	if json.Unmarshal(payload, &tool) != nil || tool.Name != "Bash" {
		return c, false, nil // another tool's: wispd keeps no calls of it
	}
	var in wire.RouterToolCall
	if err := json.Unmarshal(payload, &in); err != nil {
		return c, false, err
	}
	if in.ToolUseID == "" {
		return c, false, nil
	}
	c = report.ToolCall{Event: event, SessionID: in.SessionID, ToolUseID: in.ToolUseID, At: at, Subagent: in.AgentID != ""}
	var ms float64
	if json.Unmarshal(in.ToolInput.Timeout, &ms) == nil && ms > 0 {
		c.Timeout = maxTimeout
		if ms < float64(maxTimeout/time.Millisecond) {
			c.Timeout = time.Duration(math.Ceil(ms)) * time.Millisecond
		}
	}
	bg := bytes.TrimSpace(in.ToolInput.Background)
	c.Background = len(bg) > 0 && !bytes.Equal(bg, []byte("false")) && !bytes.Equal(bg, []byte("null"))
	return c, true, nil
}
