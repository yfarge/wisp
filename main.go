// main.go
package main

import (
	"fmt"
	"os"

	"ws/command"
	"ws/log"
)

func main() {
	verbose := false
	args := os.Args[1:]

	var filtered []string
	for _, a := range args {
		if a == "-v" {
			verbose = true
		} else {
			filtered = append(filtered, a)
		}
	}

	log.Init(verbose)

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

func printUsage() {
	fmt.Print(`ws — Workspace Orchestrator

Usage:
  ws add <name> [base-ref] [--repos a,b]
  ws remove <name> [--force] [--delete-branch] [--task]
  ws archive <name>
  ws rename <old> <new> [--branch]
  ws prune [--yes] [--older-than <days>]
  ws resume <name> | --all
  ws list [--all] [--json]
  ws info <name>
  ws pick
  ws setup [name]
  ws jump
  ws explain <name | %N>
  ws pane status <working|needs_you|done|idle|none> [--reason r] [--agent name] [--pane %N]
  ws pane set-resume [--pid owner] [--cwd dir] -- <command…> | --clear
  ws install-hooks [--remove]
  ws tmux-init
  ws import [--dry-run]
  ws db restore [backup]

Flags:
  -v         Verbose output (debug logging)

Commands:
  add        Create a workspace (worktree + tmux session); --repos makes a task, one
             session over a worktree of each repo, and add inside a task's repo joins it
  remove     Remove a workspace, its worktree and folder (refuses to lose work without --force;
             the branch stays unless --delete-branch, and only if it's merged); a task's
             workspace by its full name (backend/ENG-1), or all of them with --task
  archive    Stop a workspace's (or a task's) session and hide it, keeping everything;
             ws resume brings it back
  rename     Rename a stopped workspace or task: its folder, session and records, and its
             branch with --branch; the after-workspace-rename hook gets WS_OLD_NAME
  prune      List workspaces untouched for 30 days; --yes asks to archive or remove each
  resume     Switch to a workspace, rebuilding its session from its snapshot if it
             isn't running; --all restores every session tmux lost
  list       List workspaces (--all includes archived ones); ☾ marks dormant ones
  info       Show a workspace in full: path, branch, windows, agents, setup
  pick       The workspace picker (prefix + s runs it, always open, in session _ws)
  setup      Run setup again (in the session's setup window when it's running)
  jump       Switch to the agent waiting on you longest (prefix + N)
  explain    Show a pane's recent status changes and where they came from
  pane       Set a pane's status or resume command (what agents' hooks call)
  install-hooks  Add the status hooks to ~/.claude/settings.json (--remove takes them out)
  tmux-init  Set tmux up for status; run it from tmux.conf: run-shell "ws tmux-init"
  import     Import the old JSON workspace records (every command does this once on its own)
  db restore Replace the state database with a backup (the newest by default)

Workspaces are organized by repository:
  ~/worktrees/<repo-name>/<workspace-name>/

Sessions are named <repo>/<workspace> for cross-repo isolation. A bare
name means the workspace in the current repo, else the only one with that
name; backend/my-feature always works.

A task (ws add ENG-1 --repos backend,frontend) keeps a worktree of each
repo in ~/worktrees/ENG-1/<repo>/, in one session named ENG-1.

State lives in ~/.local/state/ws/ws.db (or $XDG_STATE_HOME/ws/ws.db), with a
daily backup in backups/ beside it, the newest 7 kept.

Examples:
  ws add my-feature              # branch off HEAD (or config default)
  ws add my-feature main         # branch off main
  ws remove my-feature           # tear down workspace
  ws add ENG-1 --repos backend,frontend   # a task across two repos
  ws rename ENG-1 ENG-2 --branch       # after ws archive ENG-1
  ws resume my-feature           # switch to it, rebuilding it if needed
  ws resume --all                # after a reboot: every session, each agent in its conversation
  ws list                        # show all workspaces
  ws list --json                 # JSON output
`)
}
