// Package claude is the adapter for Claude Code: its resume command from its command line, a task folder's settings, and, when a task's folder moves, links that keep its conversations found (LinkConversations), with a warning for each it couldn't make (WarnLinks). What Claude Code's processes, flags and trust file say (IsClaude, AgentArgs, ResumedSession, TrustTasksFolder) is gateway/claude's.
package claude

import "strings"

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
