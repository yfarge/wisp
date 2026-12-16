// Package cli is the wisp command line client: the commands you type
// (`wisp add`, `list`, `info`, `remove`, `install-hooks`, `daemon`,
// `doctor` and the rest, each a Run function main.go's switch calls), and
// `wisp _setup`, which a setup window runs. They ask wispd over the
// socket (client) for what it owns, and none opens the store. A command
// that changes several things at once asks wispd to start a workflow run
// and shows the run's lines until it ends (run_client.go).
//
// It also holds what the binary as a whole needs from it: the exit-code
// table and the error text, SetVerbose and Verbose (wisp's -v), Tab
// completion (HandleComplete), the move of ws's old state (MoveFromWs),
// and the agents' skill, which `wisp install-hooks` installs (skill).
//
// The exit-code table maps each errs code to an exit code: every one is
// 1, and none may be 2, which Claude Code reads as "block". Message is
// the text for stderr, and Finish writes it and returns the exit code.
// main.go calls Finish at most once per run, and is the only place that
// exits.
//
// It imports only two domain packages, domain-agent/caller and
// domain-platform-policy/check, to refuse an agent the user-only commands
// before it reaches wispd: db restore, daemon install and install-hooks
// run while wispd is down. Neither opens the store. Beside wire, client
// and common, it uses the gateways only for its own work: sqlite for db
// restore and the move of ws's old state, launchd for the daemon
// commands, scripts for the setup window, claude for the trust entry and
// wisp agent, process for its own path and wisp agent's command, tmux for
// add's attach, and git for prune's unsaved work. Its tests may import
// testkit too.
package cli
