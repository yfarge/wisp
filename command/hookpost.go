package command

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/spool"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// hookReach is how a hook, or a wisp pane command, reaches wispd: wispd's
// files, the kick a miss gives launchd, how long it waits for the answer,
// its clock, and the environment its request is sent from.
type hookReach struct {
	paths  client.Paths
	kick   func() error
	budget time.Duration
	now    func() time.Time
	getenv func(string) string
}

// defaultHookReach is wispd in the state folder, kicked through launchd
// without waiting, within the hook budget (hookBudget).
func defaultHookReach() (hookReach, error) {
	p, err := client.DefaultPaths()
	if err != nil {
		return hookReach{}, err
	}
	return hookReach{paths: p, kick: detachedKick, budget: hookBudget(), now: time.Now, getenv: os.Getenv}, nil
}

// client is a hook's client of wispd, sending r's environment.
func (r hookReach) client() *client.Client { return r.clientAs("hook") }

// clientAs is a client of wispd of kind (hook, router), sending r's
// environment.
func (r hookReach) clientAs(kind string) *client.Client {
	return client.New(r.paths.Socket, client.WithKind(kind), client.WithEnv(r.getenv))
}

// postHook gives env to wispd (POST /v1/hooks/{harness}) within r's
// budget, with held, the tokens Claude's env file holds, when not "". It
// gives wispd's answer and true when wispd took the hook, a refusal (a
// 4xx) in the answer's Error. On a miss (client.ErrMissed: wispd down,
// slow, without the route, of another API, or failing) it spools env for
// wispd to apply when it starts, kicks launchd (kickQuietly), and gives
// false. It never fails its caller: what goes wrong spooling goes to
// hook.log.
func (r hookReach) postHook(ctx context.Context, env wire.HookEnvelope, held string) (wire.HookAnswer, bool) {
	ans, err := r.client().PostHook(ctx, r.budget, env, held)
	var we *wire.Error
	switch {
	case err == nil:
		return ans, true
	case errors.Is(err, client.ErrMissed):
	case errors.As(err, &we):
		return wire.HookAnswer{Error: we}, true
	default:
		return wire.HookAnswer{Error: &wire.Error{Code: wire.CodeInternal, Message: err.Error()}}, true
	}
	r.spool(env)
	return wire.HookAnswer{}, false
}

// spool keeps env for wispd to apply when it starts (spool.Put), and kicks
// launchd (kickQuietly). With no state folder known it can do neither.
// What goes wrong goes to hook.log.
func (r hookReach) spool(env wire.HookEnvelope) {
	if r.paths.Spool == "" {
		logHook("spooling hook "+env.ID+" ("+env.Event+"): no state folder to spool to", "")
		return
	}
	logErr("spooling hook "+env.ID+" ("+env.Event+")", r.put(env))
}

// put is spool, saying whether it spooled env: it fails with no state
// folder to spool to. It kicks launchd either way, unless there is none.
func (r hookReach) put(env wire.HookEnvelope) error {
	if r.paths.Spool == "" {
		return errors.New("no state folder to spool to")
	}
	sp, err := spool.Open(r.paths.Spool)
	if err == nil {
		err = sp.Put(env)
	}
	kickQuietly(r.paths, r.kick, r.now())
	return err
}

// ownToken asks wispd, once, within client.ProbeBudget, for a token of
// the open agent of this hook's pane (POST /v1/agents/own, which finds the
// pane from the hook's processes). It sends no token: WISP_AGENT is unset
// when tokenForClaude asks.
func (r hookReach) ownToken() (string, error) {
	got, err := r.client().OwnAgent(context.Background(), client.ProbeBudget)
	return got.Token, err
}

// newHookEnvelope is the envelope of a hook, or a wisp pane command, run
// in tmux pane p, read as it ran: p's server, its @ws_pane tag, and what
// only the hook can read (F7). payload is encoded as given: a Claude
// hook's is claude.Input, the fields wispd reads, never Claude's raw
// input (F15). The agent is WISP_AGENT's agent id, never its secret.
func (r hookReach) newHookEnvelope(harness, event string, payload any, p tmux.Pane) (wire.HookEnvelope, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return wire.HookEnvelope{}, errs.New(errs.Internal, "encoding the hook's payload: %w", err)
	}
	env, err := wire.NewEnvelope(harness, event, data, r.now())
	if err != nil {
		return env, err
	}
	env.Pane, env.TmuxSocket, env.WsPane, env.PPID = p.ID, p.Socket, p.WsPane, os.Getppid()
	env.Cwd, _ = os.Getwd()
	if id, _, ok := agentcaller.Parse(r.getenv(actor.EnvToken)); ok {
		env.Agent = id
	}
	return env, nil
}

// hookOwner is the agent's own process, as owner and its start time.
func hookOwner(owner int, args []string) *wire.HookOwner {
	if owner == 0 {
		return nil
	}
	return &wire.HookOwner{PID: owner, Started: snapshot.StartTimes([]int{owner})[owner], Args: args}
}
