package main

import (
	"fmt"
	"os"

	"wt/internal/command"
	"wt/internal/log"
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
	case "plugin":
		command.RunPlugin(filtered[1:])
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", filtered[0])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`wt — Git Worktree + Tmux Session Manager

Usage:
  wt add <branch-name> [base-ref]
  wt remove <branch-name>
  wt resume <branch-name>
  wt list [--json] [--all]
  wt plugin install <go-import-path>
  wt plugin install-local <path>
  wt plugin remove <name>
  wt plugin list [--json]

Flags:
  -v         Verbose output (debug logging)

Commands:
  add        Create a branch, worktree, and tmux session
  remove     Remove the tmux session, worktree, and branch
  resume     Resume a tmux session for an existing worktree
  list       List worktrees and their tmux session status
  plugin     Manage plugins (install, remove, list)

Worktrees are organized by repository:
  ~/worktrees/<repo-name>/<branch>/

Sessions are named <repo>/<branch> for cross-repo isolation.

Examples:
  wt add feature-login          # branch off HEAD (or config default)
  wt add feature-login main     # branch off main
  wt remove feature-login       # clean up session + worktree
  wt resume feature-login       # resume after reboot
  wt list                       # show worktrees for current repo
  wt list --all                 # show worktrees for all repos
  wt list --json                # JSON output
  wt plugin install github.com/yousef/wt-plugin-gitspice
  wt plugin install-local ../wt-plugin-gitspice
  wt plugin list
`)
}
