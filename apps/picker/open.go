package picker

import (
	"context"
	"os"
	"strings"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/common/shellquote"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/tmux"
)

// fromShell stands in opener.client for a terminal that attached to the
// picker from outside tmux: leaving the picker detaches it, back to its
// shell. No tmux client has this name, and prefix + s records over it.
const fromShell = "shell"

// RunOpen is wisp with no arguments, at a terminal: it shows the
// always-open picker, as prefix + s does, starting it when it isn't
// running. Outside tmux it attaches this terminal to it.
func RunOpen() error {
	if err := policycheck.CheckActor(localCaller(), "picker", "open", policycheck.Facts{}); err != nil {
		return err
	}
	replaceForeignPicker()
	if tmux.SessionExists(pickSession) {
		// A running picker starts again at the top, as for prefix + s.
		if err := recordShellOrClient(); err != nil {
			return errs.New(errs.Internal, "%w", err)
		}
		if err := tmux.SendKey(tmux.SessionTarget(pickSession), "F12"); err != nil {
			return errs.New(errs.Internal, "%w", err)
		}
	} else {
		// Asked here first: a picker that can't reach wispd ends at once,
		// and its session with it, before you could read why.
		r, err := client.DefaultReach()
		if err != nil {
			return errs.New(errs.Internal, "%w", err)
		}
		if _, err := r.Ensure(context.Background(), "picker"); err != nil {
			return err
		}
		if err := startPicker(shellquote.Quote(process.Self()) + " pick --serve"); err != nil {
			return errs.New(errs.Internal, "starting the picker: %w", err)
		}
		if err := recordShellOrClient(); err != nil {
			return errs.New(errs.Internal, "%w", err)
		}
	}
	if err := tmux.AttachOrSwitch(pickSession); err != nil {
		return errs.New(errs.Internal, "opening the picker: %w", err)
	}
	return nil
}

// startPicker starts the picker's session running command, as pickBinding
// does. It starts in your home folder: the one you're in may be a task's,
// which the picker can outlive.
func startPicker(command string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if _, err := tmux.NewSession(tmux.NewSessionOptions{
		Name: pickSession, Window: "wisp", Dir: home, Width: 200, Height: 60, Command: command,
	}); err != nil {
		return err
	}
	return tmux.SetSessionOption(pickSession, "status", "off")
}

// recordShellOrClient records where the picker is opened from, for
// pickOpener: this tmux client and its sessions, or fromShell.
func recordShellOrClient() error {
	o := opener{client: fromShell}
	if os.Getenv("TMUX") != "" {
		out, err := tmux.DisplayMessage("", "#{client_name}\t#{client_session}\t#{client_last_session}")
		if err != nil {
			return err
		}
		f := append(strings.Split(out, "\t"), "", "")
		o = opener{client: f[0], prev: f[1], last: f[2]}
	}
	for _, opt := range [][2]string{{"@ws_pick_client", o.client}, {"@ws_pick_prev", o.prev}, {"@ws_pick_last", o.last}} {
		if err := tmux.SetGlobalOption(opt[0], opt[1]); err != nil {
			return err
		}
	}
	return nil
}
