package claude

import (
	"path/filepath"
	"slices"
	"strings"

	"wisp/lib/common/proc"
)

// ResumedSession is the conversation a claude command line resumes: the
// value of its --resume or -r. It is "" for a new conversation, and for a
// --resume with no value, which opens Claude's picker.
func ResumedSession(args []string) string {
	for i, a := range args {
		name, value, hasValue := strings.Cut(a, "=")
		if name != "--resume" && name != "-r" {
			continue
		}
		if hasValue {
			return value
		}
		if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			return args[i+1]
		}
		return ""
	}
	return ""
}

// AgentArgs walks up from a hook's parent process to the pane's shell
// (panePid). The owner is the process directly under the shell, which lives
// as long as the agent; args are the nearest Claude's command line on the
// way, or the owner's when there's none. Owner 0: not in that pane.
func AgentArgs(from, panePid int, procs []proc.Proc) (owner int, args []string) {
	byPID := map[int]proc.Proc{}
	for _, p := range procs {
		byPID[p.PID] = p
	}
	var found []string
	for pid, i := from, 0; pid > 1 && i < 64; i++ {
		p, ok := byPID[pid]
		if !ok {
			return 0, nil
		}
		f := strings.Fields(p.Args)
		if found == nil && IsClaude(f) {
			found = f
		}
		if pid == panePid || p.PPID == panePid {
			if found == nil {
				found = f
			}
			return pid, found
		}
		pid = p.PPID
	}
	return 0, nil
}

// UnderPrintRun reports whether the nearest Claude above a hook (from is
// the hook's parent) is a -p (--print) run. Such a run, started by the
// pane's agent or by a script, inherits the pane's $TMUX_PANE, but it
// isn't the pane's agent.
func UnderPrintRun(from int, procs []proc.Proc) bool {
	byPID := map[int]proc.Proc{}
	for _, p := range procs {
		byPID[p.PID] = p
	}
	for pid, i := from, 0; pid > 1 && i < 64; i++ {
		p, ok := byPID[pid]
		if !ok {
			return false
		}
		if f := strings.Fields(p.Args); IsClaude(f) {
			return slices.Contains(f[1:], "-p") || slices.Contains(f[1:], "--print")
		}
		pid = p.PPID
	}
	return false
}

// IsClaude reports whether a command line runs Claude Code: claude, or
// claude after an interpreter.
func IsClaude(args []string) bool {
	for i := 0; i < len(args) && i < 2; i++ {
		if filepath.Base(args[i]) == "claude" {
			return true
		}
	}
	return false
}
