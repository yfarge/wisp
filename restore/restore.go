// Package restore decides how a session comes back after tmux restarts:
// what a snapshot holds, which agent command resumes a conversation, and
// what each pane runs. Nothing here touches tmux or the database.
package restore

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Snapshot is a session's shape as last seen while tmux ran.
type Snapshot struct {
	Server   string    `json:"server"` // the tmux server's start time
	Windows  []Window  `json:"windows"`
	Activity time.Time `json:"activity"` // the session's last activity
}

// Window is one window of a snapshot.
type Window struct {
	Name   string `json:"name"`
	Layout string `json:"layout"`
	Active bool   `json:"active,omitempty"`
	Panes  []Pane `json:"panes"`
}

// Pane is one pane of a snapshot.
type Pane struct {
	ID      string `json:"id"` // @ws_pane
	Dir     string `json:"dir"`
	Command string `json:"command,omitempty"` // the foreground command line, "" for a shell
	Active  bool   `json:"active,omitempty"`
}

// Same reports whether two snapshots describe the same session, ignoring
// its activity time.
func (s Snapshot) Same(o Snapshot) bool {
	return s.Server == o.Server && reflect.DeepEqual(s.Windows, o.Windows)
}

// Record is a pane's resume command and what restore knows of it.
type Record struct {
	PaneID         string
	SessionID      string // the agent's conversation id
	Command        []string
	Cwd            string
	Tried          bool // tried in an earlier restore and never re-recorded
	TranscriptGone bool
	Duplicate      bool      // another pane resumes the same conversation
	Active         time.Time // when the pane was last used
	Live           bool      // the pane is running now, its agent in the conversation
}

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

// Proc is a process from ps.
type Proc struct {
	PID, PPID int
	Stat      string
	Args      string
}

// ForegroundCommand is the command line running in the foreground of a
// pane whose shell is panePid, or "" when the shell itself is in front.
func ForegroundCommand(panePid int, procs []Proc) string {
	var best *Proc
	for i := range procs {
		p := &procs[i]
		if p.PPID == panePid && strings.Contains(p.Stat, "+") && (best == nil || p.PID < best.PID) {
			best = p
		}
	}
	if best == nil {
		return ""
	}
	return best.Args
}

// Kind is what a restored pane does.
type Kind int

const (
	Shell  Kind = iota // a shell in the pane's directory
	Type               // a shell with the old command typed, not run
	Run                // a [[windows]] command, run again
	Resume             // the agent's resume command
	Fresh              // the agent with its flags but a new conversation
)

// Plan is what one pane runs on restore.
type Plan struct {
	Kind    Kind
	Command string
	Dir     string
}

// PlanPane decides what a pane runs: an allowed agent resumes (or starts
// fresh when it can't), a [[windows]] command runs again, anything else is
// typed at the prompt without running, and a shell stays a shell. A
// directory that's gone falls back to the worktree root.
func PlanPane(window string, p Pane, rec *Record, root string, windows map[string]string, allow []string, exists func(string) bool) Plan {
	dir := p.Dir
	if dir == "" || !exists(dir) {
		dir = root
	}
	if rec != nil && len(rec.Command) > 0 && allowed(rec.Command[0], allow) {
		if rec.Cwd != "" && exists(rec.Cwd) {
			dir = rec.Cwd
		}
		if rec.Tried || rec.TranscriptGone || rec.Duplicate {
			return Plan{Kind: Fresh, Command: Join(WithoutResume(rec.Command)), Dir: dir}
		}
		return Plan{Kind: Resume, Command: Join(rec.Command), Dir: dir}
	}
	switch {
	case p.Command == "":
		return Plan{Kind: Shell, Dir: dir}
	case runs(p.Command, windows[window]):
		return Plan{Kind: Run, Command: windows[window], Dir: dir}
	}
	return Plan{Kind: Type, Command: p.Command, Dir: dir}
}

// runs reports whether ps's line for a process is the configured command
// running. ps shows what was exec'd: pnpm dev is node /…/bin/pnpm dev, a
// script is its interpreter then its path, so the command's program may
// come after an interpreter and as a full path; its arguments must match.
func runs(psLine, command string) bool {
	want, got := strings.Fields(command), strings.Fields(psLine)
	if len(want) == 0 || len(got) < len(want) {
		return false
	}
	at := len(got) - len(want) // where the program must be
	return filepath.Base(got[at]) == filepath.Base(want[0]) && slices.Equal(got[at+1:], want[1:])
}

func allowed(program string, allow []string) bool {
	base := filepath.Base(program)
	for _, a := range allow {
		if base == a {
			return true
		}
	}
	return false
}

// Dedupe marks every pane but one on each conversation, so two panes never
// write to one conversation: a live pane keeps it, else the most recently
// active one.
func Dedupe(recs []*Record) {
	latest := map[string]*Record{}
	for _, r := range recs {
		if r.SessionID == "" {
			continue
		}
		cur, ok := latest[r.SessionID]
		if !ok || (r.Live && !cur.Live) || (r.Live == cur.Live && r.Active.After(cur.Active)) {
			latest[r.SessionID] = r
		}
	}
	for _, r := range recs {
		if r.SessionID != "" && latest[r.SessionID] != r {
			r.Duplicate = true
		}
	}
}

// Join makes a command line from argv, quoting what the shell would split.
func Join(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if a != "" && strings.IndexFunc(a, func(r rune) bool {
			return !(r == '-' || r == '_' || r == '.' || r == '/' || r == '=' || r == ':' || r == ',' || r == '@' || r == '+' ||
				(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
		}) < 0 {
			out[i] = a
		} else {
			out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(out, " ")
}

// Order sorts sessions to restore, most recently active first.
func Order(snaps map[string]Snapshot) []string {
	names := make([]string, 0, len(snaps))
	for n := range snaps {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := snaps[names[i]].Activity, snaps[names[j]].Activity
		if !a.Equal(b) {
			return a.After(b)
		}
		return names[i] < names[j]
	})
	return names
}

// LayoutSize reads a window layout's width and height: tmux's classic
// "csum,WxH,x,y…" form or its JSON form. Zero when it can't tell.
func LayoutSize(layout string) (int, int) {
	if strings.HasPrefix(layout, "{") {
		var j struct {
			L struct{ W, H int } `json:"L"`
		}
		if json.Unmarshal([]byte(layout), &j) != nil {
			return 0, 0
		}
		return j.L.W, j.L.H
	}
	parts := strings.SplitN(layout, ",", 3)
	if len(parts) < 2 {
		return 0, 0
	}
	ws, hs, ok := strings.Cut(parts[1], "x")
	if !ok {
		return 0, 0
	}
	h := hs
	if i := strings.IndexAny(hs, ",{["); i >= 0 {
		h = hs[:i]
	}
	w, err1 := strconv.Atoi(ws)
	ht, err2 := strconv.Atoi(h)
	if err1 != nil || err2 != nil {
		return 0, 0
	}
	return w, ht
}

// AgentArgs walks up from a hook's parent process to the pane's shell
// (panePid). The owner is the process directly under the shell, which lives
// as long as the agent; args are the nearest Claude's command line on the
// way, or the owner's when there's none. Owner 0: not in that pane.
func AgentArgs(from, panePid int, procs []Proc) (owner int, args []string) {
	byPID := map[int]Proc{}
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
func UnderPrintRun(from int, procs []Proc) bool {
	byPID := map[int]Proc{}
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
