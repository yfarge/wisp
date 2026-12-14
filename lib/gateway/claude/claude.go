// Package claude knows Claude Code in its own terms: the input a hook gets,
// what its transcripts hold, and what `claude agents --json` says. It runs
// the claude command; it knows nothing of wisp's statuses.
package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Input is the JSON a hook gets on stdin; only the fields wisp reads.
type Input struct {
	SessionID        string `json:"session_id"`
	TranscriptPath   string `json:"transcript_path"`
	Cwd              string `json:"cwd"`
	ToolName         string `json:"tool_name"`
	NotificationType string `json:"notification_type"`
	Source           string `json:"source"`
	Reason           string `json:"reason"` // SessionEnd: clear, resume, logout, prompt_input_exit or other
	Error            any    `json:"error"`
	AgentType        string `json:"agent_type"`   // a subagent's, or a main session's started with --agent
	NewCwd           string `json:"new_cwd"`      // CwdChanged
	IsInterrupt      bool   `json:"is_interrupt"` // PostToolUseFailure: you pressed Esc
	// ToolUseID names a tool call (PostToolUse, PostToolUseFailure), whose
	// end wispd's calls in flight wait for.
	ToolUseID string `json:"tool_use_id,omitempty"`
	// AgentID is the subagent the hook fires in; "" in the conversation's
	// own. A main session started with --agent has an agent_type and no
	// agent_id.
	AgentID string `json:"agent_id,omitempty"`
	// Fingerprint and Background are what ParseInput reads of the call's
	// input and result (Fingerprint, Background), which are never kept:
	// a PermissionRequest approves the call with its fingerprint, and a
	// PostToolUse whose call went to the background marks it.
	Fingerprint string `json:"fingerprint,omitempty"`
	Background  bool   `json:"background,omitempty"`
}

// ParseInput reads a hook's stdin. Empty input is fine.
func ParseInput(r io.Reader) (Input, error) {
	var in Input
	data, err := io.ReadAll(r)
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return in, err
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return in, err
	}
	var call struct {
		Input    json.RawMessage `json:"tool_input"`
		Response json.RawMessage `json:"tool_response"`
	}
	if err := json.Unmarshal(data, &call); err != nil {
		return in, err
	}
	in.Fingerprint, in.Background = "", false // wisp's, never Claude's
	if in.ToolName != "" {
		in.Fingerprint = Fingerprint(in.ToolName, call.Input)
		in.Background = Background(in.ToolName, call.Input, call.Response)
	}
	return in, nil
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

// ListAgents runs `claude agents --json` and returns its output.
func ListAgents(ctx context.Context) ([]byte, error) {
	return exec.CommandContext(ctx, "claude", "agents", "--json").Output()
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
