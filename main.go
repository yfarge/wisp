// main.go
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"wisp/apps/cli"
	"wisp/apps/wispd"
	"wisp/command"
	"wisp/lib/common/errs"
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
// hooks, the status line, what wisp starts detached or in a child (_run),
// and a test build's _test-run.
var background = map[string]bool{
	"hook": true, "pane": true, "status-line": true, "snapshot": true,
	"_notify": true, "_watch-agent": true, "_purge": true,
	"_hook": true, "_daemon": true, "_run": true, "_test-run": true,
}

// isBackground reports whether wisp runs for a hook or for Tab completion
// rather than for a command you typed.
func isBackground(args []string) bool {
	if _, completing := os.LookupEnv("COMP_LINE"); completing {
		return true
	}
	return len(args) > 0 && background[args[0]]
}

// movesWsState reports whether run first moves ws's old state. For wisp
// _daemon, runDaemon moves it: a failed move ends a background command
// quietly, and the daemon has to say why in its log.
func movesWsState(args []string) bool {
	return len(args) == 0 || args[0] != "_daemon"
}

// moveFromWs is command.MoveFromWs; tests replace it.
var moveFromWs = command.MoveFromWs

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// run is wisp: it returns the process's exit code, which main exits with.
// Nothing else in wisp exits; TestOnlyMainExits keeps it so.
func run(args []string, stdout, stderr io.Writer) int {
	filtered, verbose := takeVerbose(args)
	log.Init(verbose)
	if movesWsState(filtered) {
		inBackground := isBackground(filtered)
		if err := moveFromWs(inBackground); err != nil {
			if inBackground {
				return 0 // a hook or the status line stops quietly; see MoveFromWs
			}
			return cli.Finish(err, stderr)
		}
	}
	if command.HandleComplete() {
		return 0
	}

	if len(filtered) < 1 {
		printUsage(stdout)
		return 0
	}

	rest := filtered[1:]
	var err error
	switch filtered[0] {
	case "add":
		err = command.RunAdd(rest)
	case "remove":
		err = command.RunRemove(rest)
	case "resume":
		err = command.RunResume(rest)
	case "list":
		err = command.RunList(rest)
	case "setup":
		err = command.RunSetup(rest)
	case "pane":
		err = command.RunPane(rest)
	case "hook":
		return guardHook(func() error { return command.RunHook(rest) }, stderr)
	case "_notify":
		err = command.RunNotify(rest)
	case "_hook":
		return command.RunHookRouter(rest)
	case "status-line":
		err = command.RunStatusLine(rest)
	case "jump":
		err = command.RunJump(rest)
	case "explain":
		err = command.RunExplain(rest)
	case "tmux-init":
		err = command.RunTmuxInit(rest)
	case "install-hooks":
		err = command.RunInstallHooks(rest)
	case "prune":
		err = command.RunPrune(rest)
	case "archive":
		err = command.RunArchive(rest)
	case "rename":
		err = command.RunRename(rest)
	case "about":
		err = command.RunAbout(rest)
	case "done":
		err = command.RunDone(rest)
	case "title":
		err = command.RunTitle(rest)
	case "snapshot":
		err = command.RunSnapshot(rest)
	case "_watch-agent":
		err = command.RunWatchAgent(rest)
	case "pick":
		err = command.RunPick(rest)
	case "info":
		err = command.RunInfo(rest)
	case "import":
		err = command.RunImport(rest)
	case "db":
		err = command.RunDB(rest)
	case "completion":
		err = command.RunCompletion(rest)
	case "_purge":
		err = command.RunPurge(rest)
	case "migrate":
		err = command.RunMigrate(rest)
	case "workflow":
		err = command.RunWorkflow(rest)
	case "_run":
		err = command.RunRunner(rest)
	case "daemon":
		err = command.RunDaemon(rest)
	case "doctor":
		err = command.RunDoctor(rest)
	case "agent":
		err = command.RunAgent(rest)
	case "_daemon":
		return runDaemon(stderr, wispd.DefaultOptions)
	case "help", "--help", "-h":
		printUsage(stdout)
	default:
		if hidden, ok := command.Hidden(filtered[0]); ok { // a test build's
			err = hidden(rest)
			break
		}
		code := cli.Finish(errs.UsageText("unknown command: "+filtered[0]+"\n"), stderr)
		printUsage(stdout)
		return code
	}
	return cli.Finish(err, stderr)
}

// guardHook runs a Claude Code hook. A panic exits 0, written to stderr (Decision 11).
func guardHook(f func() error, stderr io.Writer) (code int) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(stderr, "wisp: panic: %v\n%s", r, debug.Stack())
			code = 0
		}
	}()
	return cli.Finish(f(), stderr)
}

// runDaemon is wisp _daemon, which launchd runs: it moves ws's old state,
// then runs wispd, which opens the store, until SIGTERM or SIGINT. It logs
// to stderr, launchd's log file, and returns the process's exit code. A
// failed move stops it starting, with the reason in the log, and waits as
// wispd does when it can't start. defaults is wispd.DefaultOptions.
func runDaemon(stderr io.Writer, defaults func() (wispd.Options, error)) int {
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	opts, err := defaults()
	if err != nil {
		logger.Error(err.Error())
		return wispd.ExitCode(err)
	}
	opts.Logf = func(format string, args ...any) { logger.Info(fmt.Sprintf(format, args...)) }
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := moveFromWs(false); err != nil {
		logger.Error("wispd couldn't start: " + err.Error())
		wispd.WaitAfterFailedStart(ctx, opts)
		return wispd.ExitCode(err)
	}
	return wispd.ExitCode(wispd.Run(ctx, opts)) // Run logs its own errors
}

func printUsage(w io.Writer) { fmt.Fprint(w, usage) }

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
  wisp agent claude -- <command…>
  wisp pick
  wisp setup [<task>[/<repo>]]
  wisp workflow list [--all] | show <id> | resume <id> | cancel <id> [--abandon]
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
  wisp doctor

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
  agent      Run an agent's command with a token of its pane's agent, which wispd starts, so wisp
             knows the agent by it; agent windows type it. Without wispd it runs without one
  prune      List tasks untouched for 30 days; --yes asks to archive or remove each
  resume     Switch to a task, rebuilding its session from its snapshot if it
             isn't running; --all restores every session tmux lost
  list       List tasks, with their repos (--all includes archived ones); ☾ marks dormant ones
  info       Show a task, or one repo's worktree, in full: paths, branches, windows, agents, setup
  pick       The task picker (prefix + s runs it, always open, in session _wisp)
  setup      Run setup again, for each repo in the task or one (in its setup window when the
             session is running)
  workflow   Workflow runs: list the unfinished ones (--all the ended too), show one, resume
             a parked or interrupted one, or cancel one, undoing it; --abandon leaves one
             past its point of no return, or parked in its undo, as it is
  jump       Switch to the agent waiting on you longest (prefix + N)
  explain    Show a pane's recent status changes and where they came from
  pane       Set a pane's status or resume command (what agents' hooks call)
  install-hooks  Add the status hooks to ~/.claude/settings.json and install wispd
             (--remove takes the hooks out and leaves wispd)
  tmux-init  Set tmux up for status; run it from tmux.conf: run-shell "wisp tmux-init"
  import     Import the old JSON records (a command that opens the database does this
             once on its own)
  migrate    Move every lone worktree and task from the old layout (worktree_dir) into
             tasks_dir; prints the plan, and --yes moves them. --name backend/x=y moves one
             as the task y. Safe to run again
  completion Print Tab completion for your shell: eval "$(wisp completion zsh)" in ~/.zshrc
  db restore Replace the state database with a backup (the newest by default)
  daemon     wispd, the background daemon wisp requires: it owns the database and answers
             list, info, workflow and the picker. A launch agent, which install-hooks
             installs: install (--dry-run prints it), uninstall, status, logs (-n lines,
             -f follows)
  doctor     What wispd knows: its build and uptime against this wisp, launchd's state, the
             spool's counts, and parked and interrupted runs; it doesn't start wispd, and
             exits 1 when it doesn't answer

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
  wisp rename ENG-1 ENG-2 --branch         # after wisp archive ENG-1
  wisp resume my-feature           # switch to it, rebuilding it if needed
  wisp resume --all                # after a reboot: every session, each agent in its conversation
  wisp list                        # show all tasks
  wisp list --json                 # JSON output
`
