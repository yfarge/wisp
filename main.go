// main.go
package main

import (
	"fmt"
	"os"

	"wisp/command"
	"wisp/log"
)

// takeVerbose takes wisp's -v out of args. After --, the arguments are
// someone else's (wisp pane set-resume -- <command>) and stay as they are.
func takeVerbose(args []string) (rest []string, verbose bool) {
	for i, a := range args {
		switch a {
		case "--":
			return append(rest, args[i:]...), verbose
		case "-v":
			verbose = true
		default:
			rest = append(rest, a)
		}
	}
	return rest, verbose
}

// background are the commands you don't type: Claude Code's and tmux's
// hooks, the status line, and what wisp starts detached.
var background = map[string]bool{
	"hook": true, "pane": true, "status-line": true, "snapshot": true,
	"_notify": true, "_watch-agent": true, "_purge": true, "_cleanup": true,
}

// isBackground reports whether wisp runs for a hook or for Tab completion
// rather than for a command you typed.
func isBackground(args []string) bool {
	if _, completing := os.LookupEnv("COMP_LINE"); completing {
		return true
	}
	return len(args) > 0 && background[args[0]]
}

func main() {
	filtered, verbose := takeVerbose(os.Args[1:])
	log.Init(verbose)
	command.MoveFromWs(isBackground(filtered))
	if command.HandleComplete() {
		return
	}

	if len(filtered) < 1 {
		printUsage()
		os.Exit(0)
	}

	switch filtered[0] {
	case "add":
		command.RunAdd(filtered[1:])
	case "remove":
		command.RunRemove(filtered[1:])
	case "resume":
		command.RunResume(filtered[1:])
	case "list":
		command.RunList(filtered[1:])
	case "setup":
		command.RunSetup(filtered[1:])
	case "pane":
		command.RunPane(filtered[1:])
	case "hook":
		command.RunHook(filtered[1:])
	case "_notify":
		command.RunNotify(filtered[1:])
	case "status-line":
		command.RunStatusLine(filtered[1:])
	case "jump":
		command.RunJump(filtered[1:])
	case "explain":
		command.RunExplain(filtered[1:])
	case "tmux-init":
		command.RunTmuxInit(filtered[1:])
	case "install-hooks":
		command.RunInstallHooks(filtered[1:])
	case "prune":
		command.RunPrune(filtered[1:])
	case "archive":
		command.RunArchive(filtered[1:])
	case "rename":
		command.RunRename(filtered[1:])
	case "snapshot":
		command.RunSnapshot(filtered[1:])
	case "_watch-agent":
		command.RunWatchAgent(filtered[1:])
	case "pick":
		command.RunPick(filtered[1:])
	case "info":
		command.RunInfo(filtered[1:])
	case "import":
		command.RunImport(filtered[1:])
	case "db":
		command.RunDB(filtered[1:])
	case "completion":
		command.RunCompletion(filtered[1:])
	case "_purge":
		command.RunPurge(filtered[1:])
	case "_cleanup":
		command.RunCleanup(filtered[1:])
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", filtered[0])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() { fmt.Print(usage) }

const usage = `wisp — Workspace Orchestrator

Usage:
  wisp add <name> [base-ref] [--repos a,b] [--no-attach]
  wisp remove <name> [--force] [--delete-branch] [--task]
  wisp archive <name>
  wisp rename <old> <new> [--branch]
  wisp prune [--yes] [--older-than <days>]
  wisp resume <name> [--no-attach] | --all [--no-attach]
  wisp list [--all] [--json]
  wisp info [name]
  wisp pick
  wisp setup [name]
  wisp jump
  wisp explain <name | %N>
  wisp pane status <working|needs_you|done|idle|none> [--reason r] [--agent name] [--pane %N]
  wisp pane set-resume [--pid owner] [--cwd dir] -- <command…> | --clear
  wisp install-hooks [--remove]
  wisp tmux-init
  wisp import [--dry-run]
  wisp db restore [backup]
  wisp completion <zsh|bash>

Flags:
  -v         Verbose output (debug logging)

Commands:
  add        Create a workspace (worktree + tmux session); --repos makes a task, one
             session over a worktree of each repo, and add inside a task's repo joins it
  remove     Remove a workspace, its worktree and folder (refuses to lose work without --force;
             the branch stays unless --delete-branch, and only if it's merged); a task's
             workspace by its full name (backend/ENG-1), or all of them with --task
  archive    Stop a workspace's (or a task's) session and hide it, keeping everything;
             wisp resume brings it back
  rename     Rename a stopped workspace or task: its folder, session and records, and its
             branch with --branch; the after-workspace-rename hook gets WISP_OLD_NAME
  prune      List workspaces untouched for 30 days; --yes asks to archive or remove each
  resume     Switch to a workspace, rebuilding its session from its snapshot if it
             isn't running; --all restores every session tmux lost
  list       List workspaces (--all includes archived ones); ☾ marks dormant ones
  info       Show a workspace in full: path, branch, windows, agents, setup
  pick       The workspace picker (prefix + s runs it, always open, in session _wisp)
  setup      Run setup again (in the session's setup window when it's running)
  jump       Switch to the agent waiting on you longest (prefix + N)
  explain    Show a pane's recent status changes and where they came from
  pane       Set a pane's status or resume command (what agents' hooks call)
  install-hooks  Add the status hooks to ~/.claude/settings.json (--remove takes them out)
  tmux-init  Set tmux up for status; run it from tmux.conf: run-shell "wisp tmux-init"
  import     Import the old JSON workspace records (every command does this once on its own)
  completion Print Tab completion for your shell: eval "$(wisp completion zsh)" in ~/.zshrc
  db restore Replace the state database with a backup (the newest by default)

Workspaces are organized by repository:
  ~/worktrees/<repo-name>/<workspace-name>/

Sessions are named <repo>/<workspace> for cross-repo isolation. A bare
name means the workspace in the current repo, else the only one with that
name; backend/my-feature always works.

A task (wisp add ENG-1 --repos backend,frontend) keeps a worktree of each
repo in ~/worktrees/ENG-1/<repo>/, in one session named ENG-1.

State lives in ~/.local/state/wisp/wisp.db (or $XDG_STATE_HOME/wisp/wisp.db), with a
daily backup in backups/ beside it, the newest 7 kept.

Examples:
  wisp add my-feature              # branch off HEAD (or config default)
  wisp add my-feature main         # branch off main (origin's, fetched first)
  wisp remove my-feature           # tear down workspace
  wisp add ENG-1 --repos backend,frontend   # a task across two repos
  wisp rename ENG-1 ENG-2 --branch       # after wisp archive ENG-1
  wisp resume my-feature           # switch to it, rebuilding it if needed
  wisp resume --all                # after a reboot: every session, each agent in its conversation
  wisp list                        # show all workspaces
  wisp list --json                 # JSON output
`
