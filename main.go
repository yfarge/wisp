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
	case "create":
		command.RunCreate(filtered[1:])
	case "delete":
		command.RunDelete(filtered[1:])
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
  wt create <branch-name> [base-ref]
  wt delete <branch-name>
  wt resume <branch-name>
  wt list [--json]
  wt plugin install <go-import-path>
  wt plugin install-local <path>
  wt plugin remove <name>
  wt plugin list [--json]

Flags:
  -v         Verbose output (debug logging)

Commands:
  create     Create a branch, worktree, and tmux session
  delete     Remove the tmux session, worktree, and branch
  resume     Resume a tmux session for an existing worktree
  list       List worktrees and their tmux session status
  plugin     Manage plugins (install, remove, list)

Examples:
  wt create feature-login          # branch off HEAD (or config default)
  wt create feature-login main     # branch off main
  wt delete feature-login          # clean up session + worktree
  wt resume feature-login          # resume after reboot
  wt list                          # show all worktrees
  wt list --json                   # JSON output
  wt plugin install github.com/yousef/wt-plugin-gitspice
  wt plugin install-local ../wt-plugin-gitspice
  wt plugin list
`)
}
