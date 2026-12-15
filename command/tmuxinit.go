package command

import (
	"strconv"
	"strings"

	"wisp/lib/common/actor"
	"wisp/lib/common/shellquote"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/tmux"
)

// RunTmuxInit is `wisp tmux-init`, run from tmux.conf with
// `run-shell "wisp tmux-init"`. It sets up what status needs: pane ids for
// windows and splits you add, focus tracking, the 5-second redraw, the
// window icons, the queue on the right of the status bar, prefix + N, and
// prefix + s for the picker. It reads no config and starts no purge:
// wispd's purge chore empties the trash a remove left (7b-5 F10).
// It's safe to run again. Agents may run it: it sets only wisp's own fixed
// hooks and keys, and refusing it would stop tmux setting up on a server
// started under Claude Code.
func RunTmuxInit(args []string) error {
	ws := shellquote.Quote(process.Self())
	option := func(name, value string) func() error {
		return func() error { return tmux.SetGlobalOption(name, value) }
	}
	hook := func(name, command string) func() error {
		return func() error { return tmux.SetGlobalHook(name, command) }
	}
	// The steps run in order, and the first failure stops them.
	steps := []func() error{
		option("focus-events", "on"),
		option("status-interval", "5"),
		hook("after-new-window[90]", `run-shell -b "`+ws+` pane register #{pane_id}"`),
		hook("after-split-window[90]", `run-shell -b "`+ws+` pane register #{pane_id}"`),
		hook("pane-focus-in[90]", `run-shell -b "`+ws+` pane seen #{pane_id}"`),
		hook("client-session-changed[90]", `run-shell -b "`+ws+` pane seen #{pane_id}"`),
		hook("session-window-changed[90]", `run-shell -b "`+ws+` pane seen #{pane_id}"`),
		func() error { return tmux.BindRunShell("N", actor.WithoutAgentVars(ws+" jump")) },
	}
	// Snapshots are saved at once when windows and panes come, go or are
	// renamed; the 5-second check catches the rest.
	for _, h := range []string{"after-new-window", "after-split-window", "after-kill-pane", "pane-exited", "window-renamed", "window-unlinked", "after-select-layout"} {
		steps = append(steps, hook(h+"[91]", `run-shell -b "`+ws+` snapshot"`))
	}
	const icon = "#{?@ws_icon,#{@ws_icon} ,}"
	for _, opt := range []string{"window-status-format", "window-status-current-format"} {
		steps = append(steps, func() error {
			cur, _ := tmux.ShowGlobalOption(opt)
			if strings.Contains(cur, "@ws_icon") {
				return nil
			}
			return tmux.SetGlobalOption(opt, icon+cur)
		})
	}
	steps = append(steps,
		func() error {
			right, _ := tmux.ShowGlobalOption("status-right")
			if strings.Contains(right, "status-line") {
				return nil
			}
			return tmux.SetGlobalOption("status-right", "#("+ws+" status-line)"+right)
		},
		func() error {
			if n, _ := tmux.ShowGlobalOption("status-right-length"); atoi(n) < 120 {
				return tmux.SetGlobalOption("status-right-length", "120")
			}
			return nil
		},
	)
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	replaceForeignPicker()
	removeOldPicker()
	return tmux.Source(pickBinding(ws))
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}
