package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"wisp/apps/wispd/internal/caller"
	"wisp/apps/wispd/internal/hooks"
	"wisp/lib/common/errs"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/wire"
)

// maxHookBytes bounds a hook's envelope. Claude's hook input is small; a
// transcript is read from its file, never sent.
const maxHookBytes = 1 << 20

// hook is POST /v1/hooks/{harness}: it applies a hook's envelope and
// answers the hook (hooks.Apply). It never decides who is calling: a hook
// can't wait for ps and tmux. The token the request sent keeps its agent
// on SessionStart; the tokens Claude's env file holds (wire.HeaderHeldTokens)
// are judged against the pane's agent after it. Neither is logged.
//
// An envelope of a newer format is a skew: 426, and the hook spools it
// for a newer wispd. The apply isn't cancelled when the hook gives up
// waiting: the inbox drops the copy it spools. What follows the answer
// (the transcript, the icon, the waker) runs once it is sent.
func (d Deps) hook(w http.ResponseWriter, r *http.Request) {
	var env wire.HookEnvelope
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxHookBytes)).Decode(&env); err != nil {
		write(w, nil, errs.New(errs.Usage, "the request's body isn't a hook envelope: %v", err))
		return
	}
	if env.Newer() {
		writeJSON(w, http.StatusUpgradeRequired, wire.Error{Code: wire.CodeAPIMismatch,
			Message: "this wispd reads hook envelopes of format " + strconv.Itoa(wire.EnvelopeFormat) + ", not " + strconv.Itoa(env.Format)})
		return
	}
	if err := env.Valid(); err != nil {
		write(w, nil, errs.New(errs.Usage, "%v", err))
		return
	}
	if harness := r.PathValue("harness"); env.Harness != harness {
		write(w, nil, errs.New(errs.Usage, "the envelope is %q's hook, posted as %q's", env.Harness, harness))
		return
	}
	if d.Hooks == nil {
		write(w, nil, errs.New(errs.Internal, "this wispd applies no hooks"))
		return
	}
	ev, _ := caller.FromContext(r.Context())
	req := hooks.Request{Claim: ev.Token, Held: agentcaller.ParseHeld(r.Header.Get(wire.HeaderHeldTokens))}
	ans, after, err := hooks.Apply(context.WithoutCancel(r.Context()), *d.Hooks, env, req)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	body, err := json.Marshal(ans)
	if err != nil {
		d.reply(w, nil, err)
		after()
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	after()
}
