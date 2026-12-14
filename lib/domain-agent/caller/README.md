# domain-agent/caller

Who is calling: you, or an agent and which one. Agent tokens live here too.

## Deciding

`Decide(Evidence, Lookups)` is the one place that decides. wispd's edge and the CLI both call it with the same store reads, so they agree. It returns the caller without its scope; the edge adds the sub tasks.

A caller is an agent when any of three things is true:

1. **A token.** `Wisp-Agent` (`WISP_AGENT` in a process's environment) was sent. A token that matches its agent's stored hash, while that agent is open, names the agent, its pane and its task. A token that matches nothing, or names an agent that has ended, is still an agent, with no task.
2. **A harness parent, bounded by the pane.** A process a harness adapter recognises (Claude Code) runs between the caller and the first process of its tmux pane (`#{pane_pid}`). The walk stops at that pane, so a harness above the pane, such as the one running your tests, doesn't count. With no pane, there is no parent evidence.
3. **`AI_AGENT`** was set.

`CLAUDECODE` alone is not evidence: it is you.

A command you type with `!` in Claude runs under Claude, as the agent's own commands do, and inherits `WISP_AGENT` and `AI_AGENT`, but fires no hook (Decision 37). So last, after the token and after the pane, a caller in an agent's tree (named by its token, or with a harness between it and its pane) is you, in the agent's pane and task, only when all five hold (the 7b.40 ruling):

- **(a) A shell of the agent's own Claude.** Its live parent chain is `wisp` ← a shell run with `-c` (`sh`, `bash`, `zsh`, `dash`, `ksh`, `mksh`) ← a harness process, which leads to the agent's pane with no other harness between (`Evidence.Procs`, `Evidence.Panes`). And the shell started after the agent's latest call began or ended (`Evidence.StartOf`, `InFlight.Since`), to the second. So a job a call left behind (`nohup … &`, reparented to launchd), a shell an MCP server, a `Monitor` or a nested `claude` started, and a shell that outlived its call are the agent's.
- **(b) Every call heard, none unapproved.** wispd has heard a tool call of the agent since its Claude last started or resumed a conversation (`Seen`), and no call of any tool is in flight unapproved.
- **(c) No background mark** (`Background`): no call ran in the background (`run_in_background`, a `Monitor`, a call moved there with Ctrl+B).
- **(d) Nothing unapplied** (`Lookups.Unapplied`): the spool holds no envelope, and no router request is being handled.
- **(e) Exact approval** (`Approved`): each call in flight was approved by a `PermissionRequest` that matched it alone (`turn.Approve`); none in flight counts. Approved means a `PermissionRequest` fired for the call, not that you said yes: a call you denied, one your own `PermissionRequest` hook allowed or denied, and one Claude denied count too.

Otherwise it stays the agent, as it does when any of these can't be read, when there are none to read (the CLI's own checks), and for `AI_AGENT` with no harness on the way. So a `!` command is still the agent's before the conversation's first tool call, in a Claude not started in a task folder (no router), beside an unapproved call, in a session that started before the router sent its calls, until the turn's `Stop` after wispd started or the router failed, and in `bypassPermissions` and auto mode while a call runs, since those never prompt. A command a skill runs as it loads (`` !`cmd` ``) runs as yours do and may count as yours. An agent that forges `wisp hook` posts (a `Stop`, say) can make itself look idle; rule (a) still holds.

A caller the process table doesn't list has gone before it was decided: its connection outlived it. With panes listed, so the table is read, it is an agent with no task. That only restricts: a client is alive mid-request.

Anyone else is you, in the pane the `TmuxPane` hint names when that pane is on the hint's tmux server (`TmuxSocket`). An agent's pane is the one found from its processes, never the hint. The CLI and wispd's edge give no hint without `$TMUX`: a `$TMUX_PANE` outside tmux is a stale copy.

Every signal can only restrict. When a read fails, `Decide` returns the caller as decided without it, and an error that says what failed: a process table that can't be read leaves the parent signal out, and a token and `AI_AGENT` need neither read.

## Tokens

A token is `wa1.<agent id>.<secret>`. `Issue` makes one and the sha256 of its secret; only the hash is stored (`agent.token_hash`). `ClaimOf` reads a header, and `Matches` compares in constant time.

- A reopened agent (restore, or a resume of a conversation whose agent ended) holds no token: it is cleared when the agent reopens.
- An ended agent's token names an agent with no task.
- A token goes to one process and what it runs, never to the pane's shell, tmux's environment, a stored workflow run or a log.

`wisp agent claude -- <command>` asks wispd for a token (`POST /v1/agents`, users only) and runs the command with it. A Claude you start yourself gets its token from its `SessionStart` hook (`POST /v1/agents/own`, the caller's own pane). `/own` answers 404 when the caller's pane has no open agent, 403 when the caller sent a token, and 409 when the agent already holds a token or ended while the request ran.

## Where it may import

`domain-agent` imports only `gateway/*`, `common/*` and listed domains; see `DEPENDENCIES.md`.
