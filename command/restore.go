package command

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"

	"wisp/lib/common/errs"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// processes lists every process with its parent, state and arguments:
// none when ps fails.
func processes() []snapshot.Proc {
	procs, _ := snapshot.Procs()
	return procs
}

// cliCapturer is snapshot's Capturer over st, reading the pane tags as
// the CLI does.
func cliCapturer(st *sqlite.Store) snapshot.Capturer {
	return snapshot.Capturer{
		Resolve: func(p tmux.Pane) (tmux.Pane, error) { return resolveTags(st, p) },
		Register: func(tmuxPane string) (string, error) {
			p, err := registerPane(st, tmuxPane)
			return p.WsPane, err
		},
		Logf: hookLogf,
	}
}

// RunSnapshot is `wisp snapshot`, which tmux hooks run when windows and
// panes come, go or are renamed. It asks wispd for the snapshots (POST
// /v1/snapshot), within the hook budget, and opens no store: wispd's
// snapshot chore captures every running session once the asks stop for
// 500 ms. When wispd doesn't answer, it kicks wispd and drops the ask:
// wispd's status chore captures the sessions every 5 s (7b-5 F27).
// Agents may run it: a capture records only what tmux shows.
func RunSnapshot(args []string) error {
	r, err := defaultHookReach()
	if err != nil {
		logErr("wisp snapshot", err)
		return nil // a background command: it has no one to tell
	}
	askSnapshot(r)
	return nil
}

// askSnapshot posts the ask for the snapshots through r. A refusal is
// logged; a miss kicks wispd (kickQuietly).
func askSnapshot(r hookReach) {
	err := r.clientAs("hook").Do(context.Background(), r.budget, http.MethodPost, wire.PathSnapshot, wire.Snapshot{}, nil)
	var refused *wire.Error
	switch {
	case err == nil:
	case errors.As(err, &refused):
		logErr("wisp snapshot", err)
	default:
		kickQuietly(r.paths, r.kick, r.now())
	}
}

const setResumeUsage = "usage: wisp pane set-resume [--pid <owner>] [--cwd <dir>] -- <command…>\n       wisp pane set-resume --clear"

// setResume is `wisp pane set-resume [--pid <owner>] [--cwd <dir>] -- <command…>`
// and `wisp pane set-resume --clear`, for agents to record their own resume
// command, in tmux pane target, read with read. It posts the command to
// wispd through r (rerr when r can't be had), with the agent's process:
// --pid, or the agent among this command's parents. It reports wispd's
// error, and spools the command when wispd doesn't answer.
func setResume(r hookReach, rerr error, target string, args []string, read func(target string) (tmux.Pane, error)) error {
	usage := errs.UsageText(setResumeUsage)
	clear := false
	owner := 0
	cwd, _ := os.Getwd()
	var cmd []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--clear":
			clear = true
		case "--pid", "--cwd":
			if i+1 >= len(args) {
				return usage
			}
			if args[i] == "--pid" {
				n, err := strconv.Atoi(args[i+1])
				if err != nil {
					return usage
				}
				owner = n
			} else {
				cwd = args[i+1]
			}
			i++
		case "--":
			cmd = args[i+1:]
			i = len(args)
		default:
			return usage
		}
	}
	if target == "" {
		// No --pane here: without --pid the owner is found from the
		// processes above this one, so set-resume runs inside the agent's pane.
		return errs.New(errs.NotFound, "not in a tmux pane (no $TMUX_PANE); run set-resume from the agent's pane")
	}
	if !clear && len(cmd) == 0 {
		return usage
	}
	if rerr != nil {
		return rerr
	}
	p, err := read(target)
	if err != nil {
		return err
	}
	if p.WsSession == "" {
		return nil // not a wisp session
	}
	if clear {
		return r.postPane(wire.EventPaneSetResume, wire.PaneHook{Clear: true}, p, nil, cwd)
	}
	if owner == 0 {
		owner, _ = claudeh.AgentArgs(os.Getppid(), p.PID, processes()) // the agent that ran this command
	}
	return r.postPane(wire.EventPaneSetResume, wire.PaneHook{Command: cmd}, p, hookOwner(owner, nil), cwd)
}

// resumeDeps is resume's Deps for wisp's command: its tmux stand-ins
// (listPanes, setPaneTag) and hook.log for what fails along the way.
func resumeDeps(st *sqlite.Store, cfg resume.Config) resume.Deps {
	d := resume.Deps{Store: st, Exe: process.Self(), Logf: hookLogf,
		ListPanes: func() ([]tmux.Pane, error) { return listPanes() }, SetPaneTag: setPaneTag}
	d.Config = cfg
	return d
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
