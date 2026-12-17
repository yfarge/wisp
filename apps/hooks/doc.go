// Package hooks is what Claude Code's hooks, tmux's hooks and tmux's
// status line run: `wisp hook claude <event>` (RunHook), the hook router
// `wisp _hook <PreToolUse|PostToolUse>` (RunHookRouter), `wisp pane`
// (RunPane), `wisp status-line` (RunStatusLine) and `wisp snapshot`
// (RunSnapshot).
//
// Each one hands what it read to wispd over the socket, within a budget
// (client.HookBudget; client.RouterBudget for the router, the status line
// and a SessionStart that gives Claude's env file its token), and never
// opens the store. When wispd doesn't answer in time, a
// hook or a pane command leaves its envelope in the spool for wispd to
// apply when it starts, and kicks launchd; the status line prints nothing,
// and snapshot drops its ask, as wispd's own chores capture the sessions.
// A hook never fails Claude: only its usage is an error, and main.go's
// guardHook turns a panic into exit 0.
//
// The router asks wispd which repos a tool call is about, with their hooks
// and what their permission rules say (POST /v1/router), runs those hooks
// itself in each repo's folder (taskhook.Run), and answers Claude Code. A
// call wispd misses or refuses asks you on PreToolUse and runs no repo
// hook. Its blocks and its own failures are posted to wispd, which records
// them.
//
// On SessionStart, RunHook leaves Claude's env file exporting only a token
// that holds for the pane's agent, as wispd's verdict says, and asks wispd
// for one when none does.
//
// It imports no domain: wispd decides, and the hooks run what it answers.
// Beside wire, client and common, it uses four gateways for its own work:
// tmux for the pane it runs in, process for the agent's own process,
// claude for Claude Code's input and settings, and scripts for the repo
// hooks the router runs. Its tests may import testkit too.
package hooks
