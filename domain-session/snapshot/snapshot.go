package snapshot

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
// directory that's gone falls back to the worktree root. fresh turns an
// agent's resume command into one that starts a new conversation.
func PlanPane(window string, p Pane, rec *Record, root string, windows map[string]string, allow []string, exists func(string) bool, fresh func(resume []string) []string) Plan {
	dir := p.Dir
	if dir == "" || !exists(dir) {
		dir = root
	}
	if rec != nil && len(rec.Command) > 0 && allowed(rec.Command[0], allow) {
		if rec.Cwd != "" && exists(rec.Cwd) {
			dir = rec.Cwd
		}
		if rec.Tried || rec.TranscriptGone || rec.Duplicate {
			return Plan{Kind: Fresh, Command: Join(fresh(rec.Command)), Dir: dir}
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
			return r != '-' && r != '_' && r != '.' && r != '/' && r != '=' && r != ':' && r != ',' && r != '@' && r != '+' &&
				(r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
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
