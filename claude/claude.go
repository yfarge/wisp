// Package claude knows Claude Code: what its hook events mean for a pane's
// status, what its transcripts hold, and what `claude agents --json` says.
// Nothing here touches tmux or the database.
package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"wisp/status"
)

// Input is the JSON a hook gets on stdin; only the fields wisp reads.
type Input struct {
	SessionID        string `json:"session_id"`
	TranscriptPath   string `json:"transcript_path"`
	Cwd              string `json:"cwd"`
	ToolName         string `json:"tool_name"`
	NotificationType string `json:"notification_type"`
	Source           string `json:"source"`
	Error            any    `json:"error"`
	AgentType        string `json:"agent_type"`   // set in a subagent's hooks
	NewCwd           string `json:"new_cwd"`      // CwdChanged
	IsInterrupt      bool   `json:"is_interrupt"` // PostToolUseFailure: you pressed Esc
}

// ParseInput reads a hook's stdin. Empty input is fine.
func ParseInput(r io.Reader) (Input, error) {
	var in Input
	data, err := io.ReadAll(r)
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return in, err
	}
	return in, json.Unmarshal(data, &in)
}

// Kind is what a hook event does to the pane.
type Kind int

const (
	Ignore Kind = iota
	Set         // set Status and Reason
	Stop        // a turn finished: done, or idle if you're looking at the pane
	Clear       // the session ended: no status
)

// Action is what to do for a hook event.
type Action struct {
	Kind   Kind
	Status status.Status
	Reason string
}

// Map turns a hook event into an action on the pane's status.
func Map(event string, in Input) Action {
	set := func(s status.Status, reason string) Action { return Action{Kind: Set, Status: s, Reason: reason} }
	switch event {
	case "UserPromptSubmit", "PostToolUse":
		return set(status.Working, "")
	case "PostToolUseFailure": // PostToolUse fires only for a tool that succeeded
		if !in.IsInterrupt {
			return set(status.Working, "")
		}
	case "PreToolUse":
		if in.ToolName == "AskUserQuestion" {
			return set(status.NeedsYou, status.ReasonQuestion)
		}
	case "PermissionRequest":
		return set(status.NeedsYou, status.ReasonApproval)
	case "Notification":
		switch in.NotificationType {
		case "permission_prompt":
			return set(status.NeedsYou, status.ReasonApproval)
		case "elicitation_dialog", "elicitation_url_dialog":
			return set(status.NeedsYou, status.ReasonQuestion)
		case "elicitation_response", "elicitation_complete":
			return set(status.Working, "") // you answered; the tool runs on
		}
	case "Stop":
		return Action{Kind: Stop, Status: status.Done}
	case "StopFailure":
		reason := status.ReasonFailed
		if e := errorText(in.Error); e != "" {
			reason += ": " + e
		}
		return set(status.NeedsYou, reason)
	case "SessionStart":
		if in.Source != "compact" { // compaction happens mid-turn
			return set(status.Idle, "")
		}
	case "SessionEnd":
		return Action{Kind: Clear}
	}
	return Action{Kind: Ignore}
}

func errorText(v any) string {
	switch e := v.(type) {
	case nil:
		return ""
	case string:
		return e
	case map[string]any:
		for _, k := range []string{"type", "code", "message"} {
			if s, ok := e[k].(string); ok && s != "" {
				return s
			}
		}
	}
	return strings.Trim(fmt.Sprint(v), "{}[]")
}

// TranscriptInfo is what the picker shows of an agent.
type TranscriptInfo struct {
	Title      string
	Named      string // the latest name given with /rename or by a hook; "" for none
	Recap      string
	RecapAt    time.Time
	LastPrompt string
	LastReply  string
}

// tailBytes is how much of a transcript's end is read.
const tailBytes = 512 << 10

// ReadTranscript reads the latest title, recap, prompt and reply from the
// end of a transcript. The recap is kept only while it's newer than your
// last prompt. A missing or unreadable file gives nothing.
func ReadTranscript(path string) TranscriptInfo {
	var info TranscriptInfo
	f, err := os.Open(path)
	if err != nil {
		return info
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > tailBytes {
		// Best-effort: if the seek fails the whole file is read instead.
		_, _ = f.Seek(fi.Size()-tailBytes, io.SeekStart)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	named := ""
	for sc.Scan() {
		var e struct {
			Type       string          `json:"type"`
			Subtype    string          `json:"subtype"`
			AITitle    string          `json:"aiTitle"`
			Custom     string          `json:"customTitle"`
			LastPrompt string          `json:"lastPrompt"`
			Content    json.RawMessage `json:"content"`
			Timestamp  string          `json:"timestamp"`
			// Set on user records that aren't prompts.
			IsMeta           bool `json:"isMeta"`
			IsCompactSummary bool `json:"isCompactSummary"`
			Origin           struct {
				Kind string `json:"kind"`
			} `json:"origin"`
			Message struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		switch {
		case e.Type == "ai-title" && e.AITitle != "":
			info.Title = e.AITitle
		case e.Type == "custom-title" && e.Custom != "":
			named = e.Custom
		case e.Type == "system" && e.Subtype == "away_summary":
			var s string
			if json.Unmarshal(e.Content, &s) == nil && s != "" {
				info.Recap = s
				info.RecapAt, _ = time.Parse(time.RFC3339Nano, e.Timestamp)
				if info.RecapAt.IsZero() {
					info.RecapAt = time.Now()
				}
			}
		case e.Type == "last-prompt" && e.LastPrompt != "":
			info.LastPrompt = e.LastPrompt
		case e.Type == "user" && e.Message.Role == "user" && !e.IsMeta && !e.IsCompactSummary &&
			(e.Origin.Kind == "" || e.Origin.Kind == "human"):
			if s, ok := promptText(e.Message.Content); ok {
				info.LastPrompt = s
				info.LastReply = ""
				// You've prompted since the recap, so it's out of date.
				info.Recap, info.RecapAt = "", time.Time{}
			}
		case e.Type == "assistant":
			if t := text(e.Message.Content); t != "" {
				info.LastReply = t
			}
		}
	}
	// A name the user gave with /rename wins: Claude keeps appending its own
	// title after it.
	if named != "" {
		info.Title, info.Named = named, named
	}
	return info
}

// promptText is the text of a prompt you typed: a string, or text blocks
// beside images. Tool results and the interrupt marker aren't prompts.
func promptText(content json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(content, &s) != nil {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(content, &blocks) != nil {
			return "", false
		}
		var parts []string
		for _, b := range blocks {
			switch b.Type {
			case "tool_result":
				return "", false
			case "text":
				parts = append(parts, b.Text)
			}
		}
		s = strings.Join(parts, "\n")
	}
	switch {
	case s == "", strings.HasPrefix(s, "[Request interrupted"),
		// A command Claude Code runs itself (/copy, /model) and its output.
		strings.HasPrefix(s, "<command-name>"), strings.HasPrefix(s, "<local-command-"),
		// A shell command you ran in bash mode (! git status) and its output.
		strings.HasPrefix(s, "<bash-input>"), strings.HasPrefix(s, "<bash-stdout>"), strings.HasPrefix(s, "<bash-stderr>"):
		return "", false
	case strings.HasPrefix(s, "<command-message>"):
		// A command that prompts the agent: shown as typed.
		name, args := tagText(s, "command-name"), tagText(s, "command-args")
		return strings.TrimSpace(name + " " + args), name != ""
	}
	return s, true
}

// tagText is the text inside a transcript's <tag>…</tag>.
func tagText(s, tag string) string {
	_, rest, ok := strings.Cut(s, "<"+tag+">")
	if !ok {
		return ""
	}
	in, _, _ := strings.Cut(rest, "</"+tag+">")
	return strings.TrimSpace(in)
}

// text joins the text blocks of a message's content.
func text(content json.RawMessage) string {
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		var s string
		if json.Unmarshal(content, &s) != nil {
			return "" // neither blocks nor a string
		}
		return strings.TrimSpace(s)
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, strings.TrimSpace(b.Text))
		}
	}
	return strings.Join(parts, "\n")
}

// Agent is one interactive Claude from `claude agents --json`.
type Agent struct {
	PID        int    `json:"pid"`
	Kind       string `json:"kind"`
	Status     string `json:"status"` // idle | busy
	WaitingFor string `json:"waitingFor"`
	SessionID  string `json:"sessionId"`
	Cwd        string `json:"cwd"`
	Name       string `json:"name"`
}

// ParseAgents keeps the interactive agents, the ones with a process.
func ParseAgents(data []byte) ([]Agent, error) {
	var all []Agent
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	var out []Agent
	for _, a := range all {
		if a.Kind == "interactive" && a.PID > 0 {
			out = append(out, a)
		}
	}
	return out, nil
}

// Correct checks a pane's status against what Claude itself reports, and
// returns the corrected status and whether it changed. It catches what
// fires no hook, like an Esc interrupt or a dismissed dialog.
func Correct(cur status.Status, curReason string, a Agent) (status.Status, string, bool) {
	keep := func() (status.Status, string, bool) { return cur, curReason, false }
	to := func(s status.Status, reason string) (status.Status, string, bool) { return s, reason, true }

	if a.WaitingFor != "" {
		if cur == status.NeedsYou {
			return keep()
		}
		switch a.WaitingFor {
		case "input needed", "dialog open":
			return to(status.NeedsYou, status.ReasonQuestion)
		}
		return to(status.NeedsYou, status.ReasonApproval)
	}
	switch a.Status {
	case "busy":
		if cur == status.NeedsYou || cur == status.Working {
			return keep()
		}
		return to(status.Working, "")
	case "idle":
		switch {
		case cur == status.Working:
			return to(status.Done, "")
		case cur == status.NeedsYou && (curReason == status.ReasonApproval || curReason == status.ReasonQuestion):
			return to(status.Idle, "")
		case cur == status.None:
			return to(status.Idle, "")
		}
	}
	return keep()
}

// PaneOf finds the tmux pane a process runs in by following its parents
// up to a pane's shell. parents maps pid to parent pid; panePids maps each
// pane's shell pid to its %N.
func PaneOf(pid int, parents map[int]int, panePids map[int]string) string {
	for i := 0; i < 64 && pid > 1; i++ {
		if p, ok := panePids[pid]; ok {
			return p
		}
		pid = parents[pid]
	}
	return ""
}

// notAlnum is what Claude Code turns into - when naming a directory's
// project folder under ~/.claude/projects.
var notAlnum = regexp.MustCompile(`[^a-zA-Z0-9]`)

// FindTranscript finds a conversation's file under projectsDir: in the
// folder for cwd first, else in whichever folder has it (the agent may
// have changed directory since it started). "" if there's none.
func FindTranscript(projectsDir, sessionID, cwd string) string {
	if sessionID == "" || strings.ContainsAny(sessionID, `/\*?[`) {
		return ""
	}
	name := sessionID + ".jsonl"
	if cwd != "" {
		p := filepath.Join(projectsDir, notAlnum.ReplaceAllString(cwd, "-"), name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if m, _ := filepath.Glob(filepath.Join(projectsDir, "*", name)); len(m) > 0 {
		return m[0]
	}
	return ""
}
