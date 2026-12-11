// main.go
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"wisp/apps/wispd"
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
	"_hook": true, "_migrate": true, "_daemon": true,
}

// isBackground reports whether wisp runs for a hook or for Tab completion
// rather than for a command you typed.
func isBackground(args []string) bool {
	if _, completing := os.LookupEnv("COMP_LINE"); completing {
		return true
	}
	return len(args) > 0 && background[args[0]]
}

// movesWsState reports whether the command first moves ws's old state.
// wisp _daemon doesn't: it opens no database, and a failed move can end a
// background command with os.Exit(0) before the daemon serves.
func movesWsState(args []string) bool {
	return len(args) == 0 || args[0] != "_daemon"
}

func main() {
	filtered, verbose := takeVerbose(os.Args[1:])
	log.Init(verbose)
	if movesWsState(filtered) {
		command.MoveFromWs(isBackground(filtered))
	}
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
	case "_hook":
		command.RunHookRouter(filtered[1:])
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
	case "about":
		command.RunAbout(filtered[1:])
	case "done":
		command.RunDone(filtered[1:])
	case "title":
		command.RunTitle(filtered[1:])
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
	case "migrate":
		command.RunMigrate(filtered[1:])
	case "_cleanup":
		command.RunCleanup(filtered[1:])
	case "_migrate":
		command.RunMigrateTask(filtered[1:])
	case "daemon":
		command.RunDaemon(filtered[1:])
	case "_daemon":
		os.Exit(runDaemon())
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", filtered[0])
		printUsage()
		os.Exit(1)
	}
}

// runDaemon is wisp _daemon, which launchd runs: wispd, until SIGTERM or
// SIGINT. It returns the process's exit code.
func runDaemon() int {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	logf := func(format string, args ...any) { logger.Info(fmt.Sprintf(format, args...)) }
	opts, err := wispd.DefaultOptions()
	if err != nil {
		logger.Error(err.Error())
		return wispd.ExitCode(err)
	}
	opts.Logf = logf
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return wispd.ExitCode(wispd.Run(ctx, opts)) // Run logs its own errors
}

func printUsage() { fmt.Print(usage) }

const usage = `wisp — Task Orchestrator

Usage:
  wisp add <name> [base-ref] [--repos a,b] [--about "<outcome>"] [--brief <file>] [--no-attach]
  wisp remove <task>[/<repo>] [--force] [--delete-branch]
  wisp archive [<task>]
  wisp rename <task> <new> [--branch]
  wisp prune [--yes] [--older-than <days>]
  wisp resume <task> [--no-attach] | --all [--no-attach]
  wisp list [--all] [--json]
  wisp info [<task>[/<repo>]]
  wisp about [<task>] "<outcome>" | --clear
  wisp done [<task>] "<reason>" | --clear
  wisp title "<name>"
  wisp pick
  wisp setup [<task>[/<repo>]]
  wisp jump
  wisp explain <task | %N>
  wisp pane status <working|needs_you|done|idle|none> [--reason r] [--agent name] [--pane %N]
  wisp pane set-resume [--pid owner] [--cwd dir] -- <command…> | --clear
  wisp install-hooks [--remove]
  wisp tmux-init
  wisp import [--dry-run]
  wisp migrate [--yes] [--name <old>=<new>]…
  wisp db restore [backup]
  wisp completion <zsh|bash>
  wisp daemon install [--dry-run] | uninstall | status | logs [-n N] [-f]

Flags:
  -v         Verbose output (debug logging)

Commands:
  add        Create a task: a worktree of the repo you're in (or of each --repos) in one
             tmux session; from another repo, add joins the task of that name. --about sets
             its outcome; --brief starts its first agent on the file's text
  remove     Remove a task: its worktrees, folder and session; <task>/<repo> removes one repo's
             worktree (refuses to lose work without --force; the branch stays unless
             --delete-branch, and only if it's merged)
  archive    Stop a task's session and hide it, keeping everything;
             wisp resume brings it back
  rename     Rename a stopped task: its folder, session and records, and its
             branch with --branch; the after-worktree-rename hook gets WISP_OLD_NAME
  about      Set a task's one-line outcome, shown in the picker, list and info; --clear removes it
  done       Mark a task ready to remove, with why; the user removes it; --clear withdraws
  title      For an agent: name its own conversation, from the user's next message; a /rename stays
  prune      List tasks untouched for 30 days; --yes asks to archive or remove each
  resume     Switch to a task, rebuilding its session from its snapshot if it
             isn't running; --all restores every session tmux lost
  list       List tasks, with their repos (--all includes archived ones); ☾ marks dormant ones
  info       Show a task, or one repo's worktree, in full: paths, branches, windows, agents, setup
  pick       The task picker (prefix + s runs it, always open, in session _wisp)
  setup      Run setup again, for each repo in the task or one (in its setup window when the
             session is running)
  jump       Switch to the agent waiting on you longest (prefix + N)
  explain    Show a pane's recent status changes and where they came from
  pane       Set a pane's status or resume command (what agents' hooks call)
  install-hooks  Add the status hooks to ~/.claude/settings.json (--remove takes them out)
  tmux-init  Set tmux up for status; run it from tmux.conf: run-shell "wisp tmux-init"
  import     Import the old JSON records (every command does this once on its own)
  migrate    Move every lone worktree and task from the old layout (worktree_dir) into
             tasks_dir; prints the plan, and --yes moves them. --name backend/x=y moves one
             as the task y. Safe to run again
  completion Print Tab completion for your shell: eval "$(wisp completion zsh)" in ~/.zshrc
  db restore Replace the state database with a backup (the newest by default)
  daemon     wispd, the background daemon, as a launch agent: install (--dry-run prints it),
             uninstall, status, logs (-n lines, -f follows). Optional for now: it answers only
             health and version

A task (wisp add ENG-1, or with --repos backend,frontend) keeps a worktree
of each repo in ~/.wisp/tasks/ENG-1/<repo>/, in one session named ENG-1.
A task is named ENG-1; one repo's worktree in it ENG-1/backend (or backend,
inside the task). With no name, a command takes the task you're in. Records from
the old layout still show; commands that change them say to run wisp migrate.

State lives in ~/.local/state/wisp/wisp.db (or $XDG_STATE_HOME/wisp/wisp.db), with a
daily backup in backups/ beside it, the newest 7 kept.

Examples:
  wisp add my-feature              # branch off HEAD (or config default)
  wisp add my-feature main         # branch off main (origin's, fetched first)
  wisp remove my-feature           # tear down the task
  wisp add ENG-1 --repos backend,frontend   # a task across two repos
  wisp rename ENG-1 ENG-2 --branch       # after wisp archive ENG-1
  wisp resume my-feature           # switch to it, rebuilding it if needed
  wisp resume --all                # after a reboot: every session, each agent in its conversation
  wisp list                        # show all tasks
  wisp list --json                 # JSON output
`
