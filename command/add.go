// command/add.go
package command

import (
	"context"
	"net/http"
	"os"
	"strings"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

const addUsage = add.Usage

// RunAdd is `wisp add <task> [base-ref] [--repos a,b] [--about "<outcome>"]
// [--brief <file>] [--no-attach]`: it makes the task with the repo you're
// in, or the --repos, or adds them to the task when it exists. wispd
// checks, plans and runs it (POST /v1/tasks/add); this reads the brief's
// file, follows the run, and attaches to the task's session once it
// completes, unless --no-attach or an agent ran it. With --repos and no
// name, inside a task, the repos join that task: wispd finds it from the
// folder you're in.
func RunAdd(args []string) error {
	in := wire.AddTask{RunCommand: runCommand()}
	args, in.NoAttach = takeFlag(args, "--no-attach")
	brief := ""
	for i := 0; i < len(args); i++ {
		if args[i] == "--about" && i+1 < len(args) {
			in.About = oneLineText(args[i+1])
			args = append(args[:i], args[i+2:]...)
			i--
			continue
		}
		if args[i] == "--brief" && i+1 < len(args) {
			brief = args[i+1]
			args = append(args[:i], args[i+2:]...)
			i--
			continue
		}
		if args[i] == "--repos" && i+1 < len(args) {
			for _, r := range strings.Split(args[i+1], ",") {
				if r = strings.TrimSpace(r); r != "" {
					in.Repos = append(in.Repos, r)
				}
			}
			args = append(args[:i], args[i+2:]...)
			i--
		}
	}
	if len(args) > 2 || (len(args) == 0 && len(in.Repos) == 0) {
		return errs.UsageText(addUsage)
	}
	if len(args) >= 1 {
		in.Name = args[0]
	}
	if len(args) >= 2 {
		in.Base = args[1]
	}
	if len(in.Repos) == 0 {
		repoName, err := repo.DetectRepoName(context.Background())
		if err != nil {
			return errs.New(errs.Usage, "wisp add must be run from within a git repository, or name repos with --repos")
		}
		in.Repos = []string{repoName}
	}
	if in.Name != "" {
		if err := task.ValidateName(in.Name); err != nil {
			return err
		}
	}
	if brief != "" {
		b, err := os.ReadFile(brief)
		if err != nil {
			return errs.New(errs.Internal, "reading the brief: %w", err)
		}
		in.Brief = string(b)
	}
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	return addThroughWispd(ctx, c, in)
}

// attachTo attaches to a session, or switches to it inside tmux. Tests
// stand in for it.
var attachTo = tmux.AttachOrSwitch

// addThroughWispd posts the add to wispd, says the lines it answered, each
// on its stream, then follows the run as every command does
// (watchCommand), Ctrl-C included, and attaches to the session wispd
// named once the run has completed. An add with nothing to run is done
// once its lines are said.
func addThroughWispd(ctx context.Context, c *client.Client, in wire.AddTask) error {
	sigs := make(chan os.Signal, 4)
	stop := notifySignals(sigs)
	defer stop()
	var started wire.Started
	if err := c.Do(ctx, client.CommandBudget, http.MethodPost, wire.PathAddTask, in, &started); err != nil {
		return fromWire(err)
	}
	for _, l := range started.Lines {
		printLine(wire.RunUpdate{Line: l.Text, Stream: l.Stream}, os.Stdout, os.Stderr)
	}
	if started.NoRun {
		return nil
	}
	if _, err := watchCommand(ctx, c, started, sigs, os.Stdout, os.Stderr); err != nil {
		return err
	}
	if started.Attach == "" {
		return nil
	}
	if err := attachTo(started.Attach); err != nil {
		return errs.New(errs.Internal, "failed to attach to tmux session: %w", err)
	}
	return nil
}
