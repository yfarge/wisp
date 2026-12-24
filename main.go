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

	"github.com/charmbracelet/x/term"

	"wisp/apps/cli"
	"wisp/apps/hooks"
	"wisp/apps/picker"
	"wisp/apps/wispd"
	"wisp/lib/common/errs"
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
// hooks, the status line, and what wisp and wispd start (wispd's purge
// chore runs _purge).
var background = map[string]bool{
	"hook": true, "pane": true, "status-line": true, "snapshot": true,
	"_purge": true,
	"_hook":  true, "_daemon": true,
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

// moveFromWs is cli.MoveFromWs; tests replace it.
var moveFromWs = cli.MoveFromWs

// openPicker is picker.RunOpen; tests replace it.
var openPicker = picker.RunOpen

// atTerminal reports whether you typed wisp at a terminal: its input and
// output are both one. Tests replace it.
var atTerminal = func() bool {
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		if !term.IsTerminal(f.Fd()) {
			return false
		}
	}
	return true
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// run is wisp: it returns the process's exit code, which main exits with.
// Nothing else in wisp exits; TestOnlyMainExits keeps it so.
func run(args []string, stdout, stderr io.Writer) int {
	noteArgs(args)
	filtered, verbose := takeVerbose(args)
	cli.SetVerbose(verbose)
	if movesWsState(filtered) {
		inBackground := isBackground(filtered)
		if err := moveFromWs(inBackground); err != nil {
			if inBackground {
				return 0 // a hook or the status line stops quietly; see MoveFromWs
			}
			return cli.Finish(err, stderr)
		}
	}
	if cli.HandleComplete() {
		return 0
	}

	if len(filtered) < 1 {
		if atTerminal() {
			return cli.Finish(openPicker(), stderr)
		}
		printUsage(stdout) // a script's or an agent's, which can't show the picker
		return 0
	}

	rest := filtered[1:]
	var err error
	switch filtered[0] {
	case "add":
		err = cli.RunAdd(rest)
	case "remove":
		err = cli.RunRemove(rest)
	case "resume":
		err = cli.RunResume(rest)
	case "list":
		err = cli.RunList(rest)
	case "setup":
		err = cli.RunSetup(rest)
	case "_setup":
		err = cli.RunInternalSetup(rest)
	case "pane":
		err = hooks.RunPane(rest)
	case "hook":
		return guardHook(func() error { return hooks.RunHook(rest) }, stderr)
	case "_hook":
		return hooks.RunHookRouter(rest)
	case "status-line":
		err = hooks.RunStatusLine(rest)
	case "jump":
		err = picker.RunJump(rest)
	case "explain":
		err = cli.RunExplain(rest)
	case "tmux-init":
		err = picker.RunTmuxInit(rest)
	case "install-hooks":
		err = cli.RunInstallHooks(rest)
	case "prune":
		err = cli.RunPrune(rest)
	case "archive":
		err = cli.RunArchive(rest)
	case "rename":
		err = cli.RunRename(rest)
	case "about":
		err = cli.RunAbout(rest)
	case "done":
		err = cli.RunDone(rest)
	case "title":
		err = cli.RunTitle(rest)
	case "snapshot":
		err = hooks.RunSnapshot(rest)
	case "pick":
		err = picker.RunPick(rest)
	case "info":
		err = cli.RunInfo(rest)
	case "import":
		err = cli.RunImport(rest)
	case "db":
		err = cli.RunDB(rest)
	case "completion":
		err = cli.RunCompletion(rest)
	case "_purge":
		err = wispd.RunPurge(rest)
	case "migrate":
		err = cli.RunMigrate(rest)
	case "workflow":
		err = cli.RunWorkflow(rest)
	case "daemon":
		err = cli.RunDaemon(rest)
	case "doctor":
		err = cli.RunDoctor(rest)
	case "agent":
		err = cli.RunAgent(rest)
	case "_daemon":
		return runDaemon(stderr, wispd.DefaultOptions)
	case "help", "--help", "-h":
		printUsage(stdout)
	default:
		if hidden, ok := cli.Hidden(filtered[0]); ok { // a test build's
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
  wisp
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
  -v         Print each step as add, remove, archive, rename, resume or migrate runs it

Commands:
  (none)     Open the picker, from inside tmux or out; not at a terminal, print this help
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
  import     Import the old JSON records (wispd does this once, as it starts)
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
             spool's counts, parked and interrupted runs, failing event consumers, and a
             config.toml that no longer decodes; it doesn't start wispd, and exits 1 when
             it doesn't answer, a consumer is failing or config.toml doesn't decode

A task (wisp add cache-tab, or with --repos backend,frontend) keeps a worktree
of each repo in ~/.wisp/tasks/cache-tab/<repo>/, in one session named cache-tab.
A task is named cache-tab; one repo's worktree in it cache-tab/backend (or backend,
inside the task). With no name, a command takes the task you're in. Records from
the old layout still show; commands that change them say to run wisp migrate.

State lives in ~/.local/state/wisp/wisp.db (or $XDG_STATE_HOME/wisp/wisp.db), with a
daily backup in backups/ beside it, the newest 7 kept.

Examples:
  wisp add my-feature              # branch off HEAD (or config default)
  wisp add my-feature main         # branch off main (origin's, fetched first)
  wisp remove my-feature           # tear down the task
  wisp add cache-tab --repos backend,frontend   # a task across two repos
  wisp rename cache-tab fix-login --branch  # after wisp archive cache-tab
  wisp resume my-feature           # switch to it, rebuilding it if needed
  wisp resume --all                # after a reboot: every session, each agent in its conversation
  wisp list                        # show all tasks
  wisp list --json                 # JSON output
`
