// Package caller tells an agent caller from you: it reads a Wisp-Agent header into a TokenClaim, and checks a claim against the hash an agent stores. The token's text (wa1.<agent-id>.<secret>), which Issue makes and Parse reads, is common/actor's.
//
// Decide is the one place that decides who is calling. A token that matches its agent's hash names that agent, its pane and task, while the agent is open: an ended agent's token names no task. Otherwise the caller is an agent when it sent a token, when AI_AGENT was set, or when a process a harness adapter recognises runs between it and its pane's first process, or anywhere among its parents when no pane is on the way; its pane is that pane, never the pane it names, and with none it has no task. CLAUDECODE alone is not evidence. A caller the process table doesn't list has gone: an agent with no task. Anyone else is you, in the pane the TmuxPane hint names, when that pane is on the hint's tmux server. Decide takes the evidence and the store reads (Lookups) from its caller, so wispd's edge and the CLI decide the same way, and it adds no scope: the edge adds subtasks.Scope.
//
// Local is Decide for this process, from its own evidence (its
// environment, the process table and tmux) with no store: you or an
// agent, never which agent. It is the local check of the commands refused
// to agents before wispd is reached, since some of them (db restore,
// daemon install, install-hooks) run while wispd is down. It caches the
// decision and its error by the environment's evidence, so ps and tmux
// are read once per command; the app logs the error.
package caller
