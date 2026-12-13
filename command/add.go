// command/add.go
package command

import (
	"context"
	"os"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-task/task"
)

const addUsage = `usage: wisp add <task> [base-ref] [--repos a,b] [--about "<outcome>"] [--brief <file>] [--no-attach]`

// addOptions are wisp add's flags beyond the task, repos and base ref.
type addOptions struct {
	NoAttach bool
	About    string // the task's outcome line
	Brief    string // a file to start the task's first agent with
}

// currentTaskName is the task the working directory is in, or "". Its
// error is only the store's or the config's.
func currentTaskName() (string, error) {
	st, err := openStore()
	if err != nil {
		return "", err
	}
	defer st.Close()
	cwd, err := os.Getwd()
	if err != nil {
		return "", nil
	}
	// The folder alone finds the task; a config.toml that won't load is
	// still the error.
	if _, err := loadConfig(); err != nil {
		return "", err
	}
	t, err := task.Current(st.DB, cwd)
	if err != nil || t == nil {
		return "", nil
	}
	return t.Name, nil
}

// RunAdd is `wisp add <task> [base-ref] [--repos a,b] [--no-attach]`: it
// makes the task with the repo you're in, or the --repos, or adds them to
// the task when it exists.
func RunAdd(args []string) error {
	var opt addOptions
	args, opt.NoAttach = takeFlag(args, "--no-attach")
	var repos []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--about" && i+1 < len(args) {
			opt.About = oneLineText(args[i+1])
			args = append(args[:i], args[i+2:]...)
			i--
			continue
		}
		if args[i] == "--brief" && i+1 < len(args) {
			opt.Brief = args[i+1]
			args = append(args[:i], args[i+2:]...)
			i--
			continue
		}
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
	// With --repos and no name, inside a task, the repos join that task.
	if len(args) == 0 && len(repos) > 0 {
		name, err := currentTaskName()
		if err != nil {
			return err
		}
		if name != "" {
			args = []string{name}
		}
	}
	if len(args) < 1 || len(args) > 2 {
		return errs.UsageText(addUsage)
	}

	name := args[0]
	baseRef := ""
	if len(args) >= 2 {
		baseRef = args[1]
	}
	if len(repos) == 0 {
		repoName, err := repo.DetectRepoName(context.Background())
		if err != nil {
			return errs.New(errs.Usage, "wisp add must be run from within a git repository, or name repos with --repos")
		}
		repos = []string{repoName}
	}
	return addTask(name, repos, baseRef, opt)
}

// briefOutcome is a brief's outcome line: its first non-empty line, with
// leading # characters and spaces stripped.
func briefOutcome(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#")); line != "" {
			return oneLineText(line)
		}
	}
	return ""
}

// withBrief starts the first agent window's command on the brief saved at
// path: the shell reads the file into one argument, so what's typed into
// the pane is short and has no tabs, which a shell that isn't reading yet
// could cut off or take for completion. The shell drops the brief's
// trailing newlines. It reports whether there was an agent window.
func withBrief(specs []winSpec, allow []string, path string) bool {
	for i, s := range specs {
		if isAgentCommand(s.cmd, allow) {
			specs[i].cmd = s.cmd + ` "$(cat ` + shellQuote(path) + `)"`
			return true
		}
	}
	return false
}
