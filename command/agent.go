package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/shellquote"
	"wisp/lib/domain-agent/harness"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/process"
	"wisp/lib/wire"
)

const agentUsage = "usage: wisp agent claude -- <command…>"

// RunAgent is `wisp agent <harness> -- <command…>`, which agent windows
// type: it runs the command in its own place with a token of the pane's
// agent in WISP_AGENT, so wisp knows that agent by its token. In a pane
// of a wisp task, with wispd answering, wispd starts the pane's agent
// (POST /v1/agents) and gives the token. Otherwise (outside tmux, wispd
// not answering, a pane outside wisp's tasks, an agent's own call, a
// program it can't find) it says why on stderr and runs the command
// without one. It never keeps the agent from starting: a command whose
// program isn't on PATH, or that it can't run, goes to the user's shell
// ($SHELL -c, or sh), which may know it as a function or alias.
//
// Agents may run it: wispd refuses them a token (agent/start), and the
// command runs as they do.
func RunAgent(args []string) error {
	name, argv, err := agentArgs(args)
	if err != nil {
		return err
	}
	env := os.Environ()
	_, err = exec.LookPath(argv[0])
	found := err == nil
	tok, why := "", argv[0]+" isn't a program on PATH: the shell runs it"
	if found {
		tok, why = agentToken(context.Background(), name, argv)
	}
	if why != "" {
		fmt.Fprintf(os.Stderr, "wisp: starting without a wisp token: %s\n", why)
	} else {
		env = append(slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, actor.EnvToken+"=") }), actor.EnvToken+"="+tok)
	}
	if found {
		err = process.Exec(argv, env) // it returns only when it fails
		fmt.Fprintf(os.Stderr, "wisp: %v: the shell runs it\n", err)
	}
	// The shell runs the line, as it would have without wisp agent.
	shell := shellArgv(os.Getenv, argv)
	if err = process.Exec(shell, env); err != nil && shell[0] != "/bin/sh" {
		err = process.Exec(append([]string{"/bin/sh"}, shell[1:]...), env)
	}
	return errs.New(errs.Internal, "starting %s: %w", argv[0], err)
}

// shellArgv runs argv through the user's shell ($SHELL, or /bin/sh):
// shell -c with each argument quoted, so the shell sees the same words.
func shellArgv(getenv func(string) string, argv []string) []string {
	shell := getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = shellquote.Quote(a)
	}
	return []string{shell, "-c", strings.Join(quoted, " ")}
}

// agentArgs splits wisp agent's arguments into a harness wisp knows and
// the command after --.
func agentArgs(args []string) (name string, argv []string, err error) {
	if len(args) < 3 || args[1] != "--" || !slices.ContainsFunc(harness.Adapters(), func(a harness.Adapter) bool { return a.Name() == args[0] }) {
		return "", nil, errs.UsageText(agentUsage)
	}
	return args[0], args[2:], nil
}

// agentToken asks wispd to start the agent of this process's pane and
// gives its token, or "" and why there's none.
func agentToken(ctx context.Context, name string, argv []string) (token, why string) {
	pane := os.Getenv("TMUX_PANE")
	if os.Getenv("TMUX") == "" || pane == "" {
		return "", "not in a tmux pane"
	}
	c, err := daemon(ctx)
	if err != nil {
		// One line: not the end of wispd's log, which the error adds.
		why, _, _ := strings.Cut(firstLine(err.Error()), "; the end of ")
		return "", why
	}
	in := wire.AgentStart{Harness: name, Pane: pane}
	if name == (claudeh.Adapter{}).Name() {
		in.Session = claude.ResumedSession(argv)
	}
	got, err := c.StartAgent(ctx, client.CommandBudget, in)
	var we *wire.Error
	switch {
	case errors.As(err, &we):
		return "", we.Message
	case err != nil:
		return "", firstLine(err.Error())
	}
	return got.Token, ""
}

// firstLine is text up to its first newline: an error that ends with
// wispd's log is one line here.
func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}
