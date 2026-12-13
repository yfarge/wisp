// Package wispd is the wispd daemon, which the wisp binary runs as
// `wisp _daemon`. Run keeps it to one per user, opens the store and
// migrates it before it listens (internal/compose), reads config.toml,
// serves its socket, applies the hook spool, and returns ErrRestart when
// wisp's executable, the socket file or wisp.db's file changes, or a client
// asks it to (POST /v1/restart), so launchd starts it again. Only wispd
// migrates the store: every other wisp process opens it with
// sqlite.OpenCurrent. With no wisp.db it makes one, unless backups/ holds
// copies: then wisp.db was moved aside to be restored, and Run fails to
// start, logging why, rather than make an empty one hooks would write into.
//
// It runs the event consumers (Options.Consumers, none yet) with a
// consumer.Dispatcher. Each consumer gets its place before the first drain,
// so what the drain writes is handed on. The dispatcher passes every 1 s, for
// other processes' writes, and when wispd's own writes wake it (api.Deps.Wake,
// and the drain). In a test build, WISP_TEST_CHORES=manual turns its timer
// off, so it passes only when woken; a production build ignores it.
//
// It serves reads (internal/api): GET /v1/tasks, every task's item as
// view.Assemble gives it; GET /v1/tasks/{ref}, the task a command's
// argument names (task.Resolve, in one read-only transaction, with the
// caller's Wisp-Cwd and the tmux session of its Wisp-Tmux-Pane, asked only
// when its Wisp-Tmux-Socket is wispd's own tmux server); GET /v1/runs
// (?all=1 for the ended ones too) and GET /v1/runs/{id}, where a run whose
// owner is gone reads as interrupted; and GET /v1/doctor, which `wisp doctor`
// prints: wispd's version, the schema it runs, the parked and interrupted
// runs, and the failing event consumers. A failure answers as wire.Error with
// its errs code, and a read that finds the database damaged gives the
// recovery steps. A tmux error while reading is logged once for each
// change of its text.
//
// Each of those routes passes the edge, which decides who is calling when
// a handler first asks (actor.From), once a request: caller.Decide, from
// the caller's token (Wisp-Agent), Wisp-AI-Agent, its pid's processes and
// the panes of wispd's tmux server, adding an agent's task scope. A pane
// hint counts only when its socket is wispd's server. Health, version and
// restart don't pass it. POST /v1/agents, which `wisp agent` asks, starts
// the agent of a pane of a wisp task's session on wispd's server, tagging
// and registering the pane when wisp hasn't yet, and gives a token for it,
// keeping only its hash, stored as the agent starts; agents may not ask it
// (agent/start). POST /v1/agents/own gives a token for the open agent of
// the caller's own pane, which Decide finds from its processes, to a
// caller that sent none, when that agent holds none (conflict otherwise).
//
// POST /v1/hooks/{harness} applies a hook's envelope (internal/hooks,
// through domain-status/report) and answers what the hook prints, with,
// for a SessionStart, which of the tokens Claude's env file holds
// (Wisp-Held-Tokens, agent ids and hashes only) no longer hold. It never
// decides who is calling: the envelope says, and a token the request sent
// keeps its agent. The apply isn't cancelled when the hook gives up, and
// the transcript is read after the answer. Spooled envelopes apply the
// same way (Options.Apply defaults to hooks.ApplyAll), each in its own
// transaction and once: hook_inbox holds every id applied, so a hook that
// posted and then spooled applies once. An envelope that fails on its own,
// a spooled one of another harness included, is logged and counts as
// applied; one of a newer format stays in the spool for a newer wispd. A
// hook dropped because its pane can't be confirmed is logged with the
// reason. An envelope with no time is taken as of its arrival, and one
// from a clock ahead of wispd's as of now. Neither path logs a token.
package wispd
