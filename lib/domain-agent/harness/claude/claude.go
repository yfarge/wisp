// Package claude is the adapter for Claude Code: its resume command, its command line and its processes, a task folder's settings, and, when a task's folder moves, links that keep its conversations found (LinkConversations), with a warning for each it couldn't make (WarnLinks).
package claude

import (
	"path/filepath"
	"slices"
	"strings"

	"wisp/lib/domain-session/snapshot"
)

// values is how many values a claude flag takes after it.
type values int

const (
	noValue       values = iota
	oneValue             // the next argument
	optionalValue        // the next argument, unless it's a flag
	manyValues           // every argument up to the next flag
)

// claude flags that shape a session, and their values.
var keptFlags = map[string]values{
	"--permission-mode": oneValue, "--model": oneValue, "--effort": oneValue,
	"--add-dir": manyValues, "--mcp-config": manyValues,
	"--settings": oneValue, "--plugin-dir": oneValue,
	"--dangerously-skip-permissions": noValue,
}

// claude flags that take a value but are dropped. With no value, --resume
// opens claude's conversation picker.
var droppedFlags = map[string]values{
	"--resume": optionalValue, "-r": optionalValue,
	"--session-id": oneValue, "--append-system-prompt": oneValue, "--system-prompt": oneValue,
	"--allowedTools": oneValue, "--disallowedTools": oneValue, "--output-format": oneValue,
	"--input-format": oneValue, "--fallback-model": oneValue, "--agent": oneValue, "--agents": oneValue, "--name": oneValue,
}

// ClaudeResume builds `claude --resume <id>` from a Claude's command line,
// keeping only the flags that shape a session. A -p run isn't resumable.
func ClaudeResume(args []string, sessionID string) ([]string, bool) {
	out := []string{"claude", "--resume", sessionID}
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "-p" || a == "--print" {
			return nil, false
		}
		name, _, hasValue := strings.Cut(a, "=")
		flagValues, kept := keptFlags[name]
		if !kept {
			flagValues = droppedFlags[name]
		}
		n := 0 // how many of the arguments after it are its values
		if !hasValue {
			n = countValues(args[i+1:], flagValues)
		}
		if kept {
			out = append(out, args[i:i+1+n]...)
		}
		i += n
	}
	return out, true
}

// countValues is how many of rest a flag taking these values takes.
func countValues(rest []string, v values) int {
	isFlag := func(a string) bool { return strings.HasPrefix(a, "-") }
	switch {
	case len(rest) == 0 || v == noValue:
		return 0
	case v == oneValue:
		return 1
	case v == optionalValue && isFlag(rest[0]):
		return 0
	case v == optionalValue:
		return 1
	}
	n := 0
	for n < len(rest) && !isFlag(rest[n]) {
		n++
	}
	return n
}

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

// WithoutResume is a resume command without its --resume, to start a new
// conversation with the same flags.
func WithoutResume(cmd []string) []string {
	var out []string
	for i := 0; i < len(cmd); i++ {
		if cmd[i] == "--resume" && i+1 < len(cmd) {
			i++
			continue
		}
		out = append(out, cmd[i])
	}
	return out
}

// AgentArgs walks up from a hook's parent process to the pane's shell
// (panePid). The owner is the process directly under the shell, which lives
// as long as the agent; args are the nearest Claude's command line on the
// way, or the owner's when there's none. Owner 0: not in that pane.
func AgentArgs(from, panePid int, procs []snapshot.Proc) (owner int, args []string) {
	byPID := map[int]snapshot.Proc{}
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
func UnderPrintRun(from int, procs []snapshot.Proc) bool {
	byPID := map[int]snapshot.Proc{}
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
