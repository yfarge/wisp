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
  ws add <name> [base-ref]
  ws remove <name>
  ws resume <name>
  ws list [--json]

Flags:
  -v         Verbose output (debug logging)

Commands:
  add        Create a workspace (worktree + tmux session)
  remove     Remove a workspace and its resources
  resume     Resume a workspace's tmux session
  list       List all workspaces

Workspaces are organized by repository:
  ~/worktrees/<repo-name>/<workspace-name>/

Sessions are named <repo>/<workspace> for cross-repo isolation.

Examples:
  ws add my-feature              # branch off HEAD (or config default)
  ws add my-feature main         # branch off main
  ws remove my-feature           # tear down workspace
  ws resume my-feature           # resume after reboot
  ws list                        # show all workspaces
  ws list --json                 # JSON output
`)
}
