package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"wisp/lib/client/spool"
	"wisp/lib/wire"
)

// ErrMissed means wispd didn't take a posted hook: it is down or didn't
// answer within the budget, or answered 404 (a wispd without the route),
// 426 (one that doesn't serve this API) or 5xx (one that can't apply it
// now). The hook spools its envelope for a wispd that will.
var ErrMissed = errors.New("wispd didn't take the hook")

// PostHook is POST /v1/hooks/{harness}: it gives wispd a hook's envelope
// within budget, and gives wispd's answer. held, when not "", names the
// tokens the harness's env file holds (wire.HeaderHeldTokens), never their
// secrets. A miss wraps ErrMissed and its cause. A 2xx is applied, by any
// build. Any other reply is wispd refusing the hook, a *wire.Error.
func (c *Client) PostHook(ctx context.Context, budget time.Duration, env wire.HookEnvelope, held string) (wire.HookAnswer, error) {
	var header http.Header
	if held != "" {
		header = http.Header{wire.HeaderHeldTokens: {held}}
	}
	var ans wire.HookAnswer
	rep, err := c.do(ctx, budget, http.MethodPost, wire.PathHooks+env.Harness, header, env, &ans)
	return ans, missed(ctx, rep, err)
}

// SpoolHook keeps env, a hook's envelope wispd missed, in p's spool for
// wispd to apply when it starts (spool.Put), and kicks launchd
// (KickQuietly) with kick, now being the time. With no state folder known
// it can do neither. What goes wrong spooling goes to hook.log in the
// default state folder (DefaultLogFile); it never fails its caller.
func SpoolHook(p Paths, env wire.HookEnvelope, kick func() error, now time.Time) {
	what := "spooling hook " + env.ID + " (" + env.Event + ")"
	if p.Spool == "" {
		AppLog(DefaultLogFile("hook.log"), what+": no state folder to spool to", "")
		return
	}
	sp, err := spool.Open(p.Spool)
	if err == nil {
		err = sp.Put(env)
	}
	if err != nil {
		AppLog(DefaultLogFile("hook.log"), what+": "+err.Error(), "")
	}
	KickQuietly(p, kick, now)
}

// PostRouter is POST /v1/router: it asks wispd, within budget, which of
// the call's repos' hooks the router runs, and what their rules say. A
// miss wraps ErrMissed and its cause, as PostHook's does: the router then
// asks you (PreToolUse) or spools the call (PostToolUse). A 2xx this build
// can't read is an error, not a miss: wispd answered, but its rules can't
// be read from the answer, so it is no answer of no repo. Any other reply
// is wispd refusing the call, a *wire.Error. With an error, the answer is
// empty.
func (c *Client) PostRouter(ctx context.Context, budget time.Duration, call wire.RouterCall) (wire.RouterAnswer, error) {
	var ans wire.RouterAnswer
	rep, err := c.do(ctx, budget, http.MethodPost, wire.PathRouter, nil, call, &ans)
	if err == nil {
		return ans, nil
	}
	if rep.status >= 200 && rep.status <= 299 {
		return wire.RouterAnswer{}, fmt.Errorf("wispd's answer can't be read: %w", err)
	}
	return wire.RouterAnswer{}, missed(ctx, rep, err)
}

// missed sorts a hook's reply: nil when wispd took it (any 2xx, from any
// build), err wrapped in ErrMissed when wispd missed it (down, past the
// budget, 404, 426 or 5xx), else err, wispd's refusal.
func missed(ctx context.Context, rep reply, err error) error {
	if err == nil {
		return nil
	}
	var skew *SkewError
	switch {
	case errors.Is(err, ErrUnavailable), errors.As(err, &skew),
		rep.status == http.StatusNotFound, rep.status >= 500,
		rep.status == 0 && !errors.Is(err, ctx.Err()):
		return fmt.Errorf("%w: %w", ErrMissed, err)
	case rep.status >= 200 && rep.status <= 299:
		return nil // taken: an answer this build can't read gives nothing
	}
	return err
}
