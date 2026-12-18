# domain-agent/caller

Who is calling: you, or an agent and which one. A token's claim lives here too; the token's text is `common/actor`'s.

## Deciding

`Decide(Evidence, Lookups)` is the one place that decides. wispd's edge and the CLI both call it with the same store reads, so they agree. It returns the caller without its scope; the edge adds the sub tasks.

A caller is an agent when any of three things is true:

1. **A token.** `Wisp-Agent` (`WISP_AGENT` in a process's environment) was sent. A token that matches its agent's stored hash, while that agent is open, names the agent, its pane and its task. A token that matches nothing, or names an agent that has ended, is still an agent, with no task.
2. **A harness parent.** A process a harness adapter recognises (Claude Code) runs between the caller and the first process of its tmux pane (`#{pane_pid}`). The walk stops at that pane, so a harness above the pane, such as the Claude that started the tmux server, doesn't count. With no pane of the listed server on the way (a Claude in another tmux server, in a plain terminal or in an IDE), the walk goes on to pid 1, and a harness anywhere on it counts: the caller is an agent with no task. In tests the walk also stops at the test that runs the caller, so the Claude that runs the tests doesn't make the tests' commands an agent's: in a go test binary at that binary's own process, and in a test build of wisp (`-tags wisptest`) at any go test binary (a `*.test` process). The shipped build never stops there.
3. **`AI_AGENT`** was set.

`CLAUDECODE` alone is not evidence: it is you.

A caller the process table doesn't list has gone before it was decided: its connection outlived it. It is an agent with no task, whether or not tmux lists panes. That only restricts: a client is alive mid-request.

Anyone else is you, in the pane the `TmuxPane` hint names when that pane is on the hint's tmux server (`TmuxSocket`). An agent's pane is the one found from its processes, never the hint. The CLI and wispd's edge give no hint without `$TMUX`: a `$TMUX_PANE` outside tmux is a stale copy.

Every signal can only restrict. When a read fails, `Decide` returns the caller as decided without it, and an error that says what failed: a process table that can't be read leaves the parent signal out, tmux failing leaves no pane (the walk still goes on to pid 1), and a token and `AI_AGENT` need neither read.

A caller with no token and no `AI_AGENT` costs one ps read, in wispd and in `Local`, wherever it runs.

## Deciding for this process

`Local()` is `Decide` for the process that calls it, from its own evidence: `WISP_AGENT`, `AI_AGENT`, `$TMUX` and `$TMUX_PANE`, the process table and tmux's panes, with no store. It says you or an agent, never which agent, which is enough for a rule that always refuses an agent. The apps check it for the commands refused to agents before wispd is reached (`db restore`, `daemon install|uninstall`, `install-hooks`, `pick`, `jump`, `migrate`, `import`, `workflow cancel --abandon`), since some of them run while wispd is down. deplint lets an app import this package and `domain-platform-policy/check`, and no other domain package.

`Local` decides once per set of environment variables, so a command reads ps and tmux once, and returns the error with the decision each time; the app writes it to `hook.log` as `deciding who is calling: <err>`. `ForgetLocal` drops the decision, for tests.

## Tokens

A token is `wa1.<agent id>.<secret>`. `common/actor`'s `Issue` makes one and the sha256 of its secret, and its `Parse` reads one; only the hash is stored (`agent.token_hash`). `ClaimOf` reads a header, and `Matches` compares in constant time.

- A reopened agent (restore, or a resume of a conversation whose agent ended) holds no token: it is cleared when the agent reopens.
- An ended agent's token names an agent with no task.
- A token goes to one process and what it runs, never to the pane's shell, tmux's environment, a stored workflow run or a log.

`wisp agent claude -- <command>` asks wispd for a token (`POST /v1/agents`, users only) and runs the command with it. A Claude you start yourself gets its token from its `SessionStart` hook (`POST /v1/agents/own`, the caller's own pane). `/own` answers 404 when the caller's pane has no open agent, 403 when the caller sent a token, and 409 when the agent already holds a token or ended while the request ran.

## Where it may import

`domain-agent` imports only `gateway/*`, `common/*` and listed domains; see `DEPENDENCIES.md`.
