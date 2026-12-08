// command/add.go
package command

import (
	"fmt"
	"os"
	"strings"

	"wisp/config"
)

// addOptions are wisp add's flags beyond the task, repos and base ref.
type addOptions struct {
	NoAttach bool
	About    string // the task's outcome line
	Brief    string // a file to start the task's first agent with
}

// RunAdd is `wisp add <task> [base-ref] [--repos a,b] [--no-attach]`: it
// makes the task with the repo you're in, or the --repos, or adds them to
// the task when it exists.
func RunAdd(args []string) {
	var opt addOptions
	args, opt.NoAttach = takeFlag(args, "--no-attach")
	var repos []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--repos" && i+1 < len(args) {
			for _, r := range strings.Split(args[i+1], ",") {
				if r = strings.TrimSpace(r); r != "" {
					repos = append(repos, r)
				}
			}
			args = append(args[:i], args[i+2:]...)
			i--
		}
	}
	if len(args) < 1 || len(args) > 2 {
		fmt.Fprintln(os.Stderr, "usage: wisp add <task> [base-ref] [--repos a,b] [--no-attach]")
		os.Exit(1)
	}

	name := args[0]
	baseRef := ""
	if len(args) >= 2 {
		baseRef = args[1]
	}
	if len(repos) == 0 {
		repoName, err := config.DetectRepoName()
		if err != nil {
			fatal("wisp add must be run from within a git repository, or name repos with --repos")
		}
		repos = []string{repoName}
	}
	addTask(name, repos, baseRef, opt)
}
