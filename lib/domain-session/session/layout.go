package session

import (
	"context"
	"fmt"
	"strings"

	"wisp/lib/common/qid"
	"wisp/lib/common/shellquote"
	"wisp/lib/common/stdio"
	sessionconfig "wisp/lib/domain-session/config"
	"wisp/lib/gateway/tmux"
)

// Window is one window of a task's session to open: its name, its folder
// and the line typed into it. An agent window's line starts its agent,
// which the agent's harness wraps (claude.StartCommand) before Open types
// it.
type Window struct {
	Name, Dir, Command string
	Agent              bool
}

// Task is the task a session is laid out for: its folder, where its agent
// windows open, and wisp's path, which a window waiting for setup runs.
type Task struct {
	Folder, Exe string
}

// Repo is one worktree of the task, as its windows see it: its repo's
// short name, its folder, its address (task/repo), and whether the repo
// has setup.
type Repo struct {
	Name, Path, Address string
	HasSetup            bool
}

// Tags are what Open gives a session it starts: the task it is tagged
// with (its @ws_session), and its environment, which every window opened
// in it inherits (the task's WISP_NUMBER).
type Tags struct {
	Task qid.Qid
	Env  map[string]string
}

// Layout is a task's windows in order: each agent window once, at the
// task folder, so one agent works across the repos (isAgent says which,
// by its command); then each repo's windows, every other window once per
// repo, named repo:window, in that repo's worktree.
func Layout(t Task, repos []Repo, cfg sessionconfig.Section, isAgent func(cmd string) bool) []Window {
	var out []Window
	for _, win := range cfg.Windows {
		if isAgent(win.Command) {
			out = append(out, Window{win.Name, t.Folder, win.Command, true})
		}
	}
	for _, r := range repos {
		out = append(out, RepoLayout(t, r, cfg, isAgent)...)
	}
	return out
}

// RepoLayout is one repo's windows in a task: a repo joining a running
// task's session gets these.
func RepoLayout(t Task, r Repo, cfg sessionconfig.Section, isAgent func(cmd string) bool) []Window {
	var out []Window
	for _, win := range cfg.Windows {
		if isAgent(win.Command) {
			continue
		}
		out = append(out, Window{r.Name + ":" + win.Name, r.Path, WaitForSetup(win, r, t.Exe), false})
	}
	return out
}

// WaitForSetup is a window's command, held until the repo's setup
// succeeds when the window waits for setup and the repo has setup. A
// failed setup holds it until a rerun succeeds.
func WaitForSetup(win sessionconfig.Window, r Repo, exe string) string {
	if r.HasSetup && win.WaitForSetup && win.Command != "" {
		return WaitCommand(exe, r.Address) + " && " + win.Command
	}
	return win.Command
}

// WaitCommand is the command a wait_for_setup window runs before its own:
// it returns once address's setup succeeds, waiting through failures for
// a rerun.
func WaitCommand(exe, address string) string {
	return shellquote.Quote(exe) + " setup --wait --until-success " + shellquote.Quote(address)
}

// Open opens the windows ws in the session name, in order, starting the
// session with the first when it isn't running, tagged with tags.Task and
// carrying tags.Env, and types each window's command. Windows are
// addressed by id, since names like backend:server read as targets. None
// of them gets an agent's variables (actor.AgentVars): what runs in them
// isn't the agent that may have run wisp. A session it starts takes the
// environment of ctx's run (stdio.Env), as one started from your shell
// would, and so does a tmux server it starts.
func Open(ctx context.Context, name string, ws []Window, tags Tags) error {
	for i, w := range ws {
		var out string
		var err error
		if i == 0 && !tmux.SessionExists(name) {
			out, err = tmux.NewSession(tmux.NewSessionOptions{Name: name, Window: w.Name, Dir: w.Dir, Format: "#{pane_id}",
				Env: tags.Env, ID: string(tags.Task), Environ: stdio.Env(ctx)})
			if err == nil {
				err = KeepAgentOut(name, out, w.Dir)
			}
		} else {
			if i == 0 {
				_, err = tmux.KeepAgentOut(name)
			}
			if err == nil {
				out, err = tmux.NewWindow(name, w.Name, w.Dir, "#{pane_id}")
			}
		}
		if err != nil {
			return fmt.Errorf("opening %s in %s: %v", w.Name, name, err)
		}
		if w.Command != "" {
			if err := tmux.SendLine(out, w.Command); err != nil {
				return fmt.Errorf("running %s in %s: %v", w.Name, name, err)
			}
		}
	}
	return nil
}

// KeepAgentOut keeps an agent's variables (actor.AgentVars) out of a new
// session's windows; its first pane, which started before that could be
// done, starts again in dir if it got any.
func KeepAgentOut(session, firstPane, dir string) error {
	had, err := tmux.KeepAgentOut(session)
	if err != nil || !had {
		return err
	}
	return tmux.RestartPane(firstPane, dir)
}

// Unopened are the windows of ws the session name hasn't got, by name:
// what a step tried again still has to open. A session not running has
// none.
func Unopened(name string, ws []Window) []Window {
	out, err := tmux.ListWindows(name, "#{window_name}")
	if err != nil {
		return ws
	}
	open := map[string]bool{}
	for _, w := range strings.Split(out, "\n") {
		open[w] = true
	}
	var missing []Window
	for _, w := range ws {
		if !open[w.Name] {
			missing = append(missing, w)
		}
	}
	return missing
}
