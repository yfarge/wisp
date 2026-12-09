package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/status"
)

func TestMapHookEvents(t *testing.T) {
	cases := []struct {
		event string
		input string
		want  Action
	}{
		{"UserPromptSubmit", `{}`, Action{Kind: Set, Status: status.Working}},
		{"PostToolUse", `{"tool_name":"Bash"}`, Action{Kind: Set, Status: status.Working}},
		{"PreToolUse", `{"tool_name":"AskUserQuestion"}`, Action{Kind: Set, Status: status.NeedsYou, Reason: status.ReasonQuestion}},
		{"PreToolUse", `{"tool_name":"Bash"}`, Action{Kind: Ignore}},
		{"PermissionRequest", `{"tool_name":"Bash"}`, Action{Kind: Set, Status: status.NeedsYou, Reason: status.ReasonApproval}},
		{"Notification", `{"notification_type":"permission_prompt"}`, Action{Kind: Set, Status: status.NeedsYou, Reason: status.ReasonApproval}},
		{"Notification", `{"notification_type":"elicitation_dialog"}`, Action{Kind: Set, Status: status.NeedsYou, Reason: status.ReasonQuestion}},
		{"Notification", `{"notification_type":"elicitation_url_dialog"}`, Action{Kind: Set, Status: status.NeedsYou, Reason: status.ReasonQuestion}},
		// Sent once you've answered; the MCP tool runs on.
		{"Notification", `{"notification_type":"elicitation_response"}`, Action{Kind: Set, Status: status.Working}},
		{"Notification", `{"notification_type":"elicitation_complete"}`, Action{Kind: Set, Status: status.Working}},
		// A tool you approved that failed: PostToolUse fires only on success.
		{"PostToolUseFailure", `{"tool_name":"Bash","error":"exit 1"}`, Action{Kind: Set, Status: status.Working}},
		// Your Esc aborted it: the turn is over, not working.
		{"PostToolUseFailure", `{"tool_name":"Bash","is_interrupt":true}`, Action{Kind: Ignore}},
		{"Notification", `{"notification_type":"idle_prompt"}`, Action{Kind: Ignore}},
		{"Notification", `{"notification_type":"auth_success"}`, Action{Kind: Ignore}},
		{"Stop", `{}`, Action{Kind: Stop, Status: status.Done}},
		{"StopFailure", `{"error":"rate_limit"}`, Action{Kind: Set, Status: status.NeedsYou, Reason: "failed: rate_limit"}},
		{"StopFailure", `{}`, Action{Kind: Set, Status: status.NeedsYou, Reason: "failed"}},
		{"SessionStart", `{"source":"startup"}`, Action{Kind: Set, Status: status.Idle}},
		{"SessionStart", `{"source":"resume"}`, Action{Kind: Set, Status: status.Idle}},
		{"SessionStart", `{"source":"compact"}`, Action{Kind: Ignore}},
		{"SessionEnd", `{}`, Action{Kind: Clear}},
		{"SubagentStop", `{}`, Action{Kind: Ignore}},
	}
	for _, c := range cases {
		in, err := ParseInput(strings.NewReader(c.input))
		if err != nil {
			t.Fatal(err)
		}
		if got := Map(c.event, in); got != c.want {
			t.Errorf("Map(%s, %s) = %+v, want %+v", c.event, c.input, got, c.want)
		}
	}
}

func TestParseInputKeepsTheSessionAndTranscript(t *testing.T) {
	in, err := ParseInput(strings.NewReader(`{"session_id":"abc","transcript_path":"/t.jsonl","cwd":"/w","extra":{"x":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	if in.SessionID != "abc" || in.TranscriptPath != "/t.jsonl" || in.Cwd != "/w" {
		t.Errorf("input = %+v", in)
	}
}

func TestParseInputToleratesEmptyStdin(t *testing.T) {
	if _, err := ParseInput(strings.NewReader("")); err != nil {
		t.Errorf("empty stdin: %v", err)
	}
}

func TestReadTranscriptTakesTheLatestTitleRecapPromptAndReply(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	lines := []string{
		`{"type":"ai-title","aiTitle":"Old title"}`,
		`{"type":"user","message":{"role":"user","content":"first question"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"first answer"}]}}`,
		`{"type":"system","subtype":"away_summary","content":"The recap.","timestamp":"2026-11-19T16:10:37.918Z"}`,
		`{"type":"ai-title","aiTitle":"Fix the importer"}`,
		`{"type":"last-prompt","lastPrompt":"why does it fail?"}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash"}]}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Because the path is empty."}]}}`,
		`not json`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	info := ReadTranscript(path)

	if info.Title != "Fix the importer" {
		t.Errorf("title = %q", info.Title)
	}
	if info.Recap != "The recap." || info.RecapAt.IsZero() {
		t.Errorf("recap = %q at %v", info.Recap, info.RecapAt)
	}
	if info.LastPrompt != "why does it fail?" {
		t.Errorf("last prompt = %q", info.LastPrompt)
	}
	if info.LastReply != "Because the path is empty." {
		t.Errorf("last reply = %q", info.LastReply)
	}
}

func TestReadTranscriptOfAMissingFileIsEmpty(t *testing.T) {
	if info := ReadTranscript(filepath.Join(t.TempDir(), "nope.jsonl")); info != (TranscriptInfo{}) {
		t.Errorf("info = %+v", info)
	}
}

func TestParseAgentsKeepsInteractiveOnes(t *testing.T) {
	data := `[
	  {"id":"b1","kind":"background","state":"blocked","cwd":"/x"},
	  {"pid":2284,"kind":"interactive","status":"idle","sessionId":"s1","cwd":"/w"},
	  {"pid":2290,"kind":"interactive","status":"busy","sessionId":"s2","cwd":"/w","waitingFor":"permission prompt"}
	]`
	agents, err := ParseAgents([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 2 || agents[0].PID != 2284 || agents[1].WaitingFor != "permission prompt" {
		t.Errorf("agents = %+v", agents)
	}
}

func TestCorrect(t *testing.T) {
	cases := []struct {
		name       string
		cur        status.Status
		curReason  string
		agent      Agent
		want       status.Status
		wantReason string
		change     bool
	}{
		{"esc interrupt: working but idle", status.Working, "", Agent{Status: "idle"}, status.Done, "", true},
		{"busy but idle missed a prompt", status.Idle, "", Agent{Status: "busy"}, status.Working, "", true},
		{"busy agrees with working", status.Working, "", Agent{Status: "busy"}, status.Working, "", false},
		{"waiting on a permission prompt", status.Working, "", Agent{Status: "busy", WaitingFor: "permission prompt"}, status.NeedsYou, status.ReasonApproval, true},
		{"waiting for input", status.Working, "", Agent{Status: "idle", WaitingFor: "input needed"}, status.NeedsYou, status.ReasonQuestion, true},
		{"needs you while busy stays", status.NeedsYou, status.ReasonApproval, Agent{Status: "busy"}, status.NeedsYou, status.ReasonApproval, false},
		{"approval dismissed with esc", status.NeedsYou, status.ReasonApproval, Agent{Status: "idle"}, status.Idle, "", true},
		{"failed turn stays until answered", status.NeedsYou, "failed: rate_limit", Agent{Status: "idle"}, status.NeedsYou, "failed: rate_limit", false},
		{"done stays done", status.Done, "", Agent{Status: "idle"}, status.Done, "", false},
		{"no status yet, idle claude", status.None, "", Agent{Status: "idle"}, status.Idle, "", true},
	}
	for _, c := range cases {
		got, reason, change := Correct(c.cur, c.curReason, c.agent)
		if got != c.want || reason != c.wantReason || change != c.change {
			t.Errorf("%s: Correct = %q %q %v, want %q %q %v", c.name, got, reason, change, c.want, c.wantReason, c.change)
		}
	}
}

func TestPaneOfFollowsParentsToThePaneShell(t *testing.T) {
	parents := map[int]int{500: 400, 400: 300, 300: 1, 900: 1}
	panePids := map[int]string{300: "%3", 700: "%7"}
	if got := PaneOf(500, parents, panePids); got != "%3" {
		t.Errorf("PaneOf(500) = %q, want %%3", got)
	}
	if got := PaneOf(900, parents, panePids); got != "" {
		t.Errorf("PaneOf(900) = %q, want none", got)
	}
}

func TestReadTranscriptDropsARecapOlderThanTheLastPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	lines := []string{
		`{"type":"system","subtype":"away_summary","content":"Old recap.","timestamp":"2026-11-19T16:10:37.918Z"}`,
		`{"type":"user","message":{"role":"user","content":"next question"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"next answer"}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info := ReadTranscript(path)
	if info.Recap != "" || !info.RecapAt.IsZero() {
		t.Errorf("recap = %q, want none: you've prompted since", info.Recap)
	}
	if info.LastPrompt != "next question" || info.LastReply != "next answer" {
		t.Errorf("exchange = %q / %q", info.LastPrompt, info.LastReply)
	}
}

func TestParseInputReadsTheAgentTypeAndNewDirectory(t *testing.T) {
	in, err := ParseInput(strings.NewReader(`{"session_id":"S","agent_type":"Explore","new_cwd":"/wt/api","cwd":"/wt"}`))
	if err != nil || in.AgentType != "Explore" || in.NewCwd != "/wt/api" || in.Cwd != "/wt" {
		t.Errorf("ParseInput = %+v, %v", in, err)
	}
}

func TestFindTranscriptLooksInTheCwdsFolderThenEverywhere(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string) string {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	here := write("-Users-y-worktrees-backend-a/s1.jsonl")
	if got := FindTranscript(dir, "s1", "/Users/y/worktrees/backend/a"); got != here {
		t.Errorf("in the cwd's folder: %q", got)
	}
	// It moved directory since it started: found in whichever folder has it.
	moved := write("-Users-y-worktrees-backend-b/s2.jsonl")
	if got := FindTranscript(dir, "s2", "/Users/y/worktrees/backend/b/apps"); got != moved {
		t.Errorf("elsewhere: %q", got)
	}
	if got := FindTranscript(dir, "nope", "/x"); got != "" {
		t.Errorf("missing: %q", got)
	}
	if got := FindTranscript(dir, "", "/x"); got != "" {
		t.Errorf("no session id: %q", got)
	}
}

// Compaction summaries, task notifications and injected messages are user
// records too, but not prompts: they don't replace the exchange.
func TestReadTranscriptSkipsUserRecordsThatArentPrompts(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(`{"type":"user","message":{"role":"user","content":"why does it flake?"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"A race in setup."}]}}
{"type":"user","message":{"role":"user","content":"<task-notification>done</task-notification>"},"origin":{"kind":"task-notification"}}
{"type":"user","message":{"role":"user","content":"This session is being continued"},"isCompactSummary":true}
{"type":"user","message":{"role":"user","content":"<system-reminder>x</system-reminder>"},"isMeta":true}
{"type":"user","message":{"role":"user","content":"[Request interrupted by user]"}}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ReadTranscript(p)
	if got.LastPrompt != "why does it flake?" || got.LastReply != "A race in setup." {
		t.Errorf("prompt %q, reply %q", got.LastPrompt, got.LastReply)
	}
}

// A prompt with an image or a long paste comes as text blocks.
func TestReadTranscriptReadsAPromptGivenAsBlocks(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(`{"type":"user","message":{"role":"user","content":"first"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"ok"}]}}
{"type":"user","message":{"role":"user","content":[{"type":"image"},{"type":"text","text":"what's wrong here?"}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"x"}]}}
{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ReadTranscript(p)
	if got.LastPrompt != "what's wrong here?" || got.LastReply != "" {
		t.Errorf("prompt %q, reply %q", got.LastPrompt, got.LastReply)
	}
}

// A command Claude Code runs itself (/copy) isn't a prompt; one that
// prompts the agent (a skill) is, shown as you typed it.
func TestReadTranscriptTellsSlashCommandsApart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(`{"type":"user","message":{"role":"user","content":"<command-message>grilling</command-message>\n<command-name>/grilling</command-name>\n<command-args>the rename plan</command-args>"},"origin":{"kind":"human"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Q1: ..."}]}}
{"type":"user","message":{"role":"user","content":"<local-command-caveat>Caveat</local-command-caveat>"},"isMeta":true}
{"type":"user","message":{"role":"user","content":"<command-name>/copy</command-name>\n<command-message>copy</command-message>-"}}
{"type":"user","message":{"role":"user","content":"<command-name>/model</command-name>\n<command-args>opus</command-args>"}}
{"type":"user","message":{"role":"user","content":"<local-command-stdout>Copied to clipboard</local-command-stdout>"}}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ReadTranscript(p)
	if got.LastPrompt != "/grilling the rename plan" || got.LastReply != "Q1: ..." {
		t.Errorf("prompt %q, reply %q", got.LastPrompt, got.LastReply)
	}
}

// A `! git status` you run in Claude's bash mode is recorded as user
// records too: the command and its output. Neither is a prompt, so they
// mustn't replace the exchange or wipe the recap.
func TestReadTranscriptSkipsBashModeRecords(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(`{"type":"user","message":{"role":"user","content":"why does it flake?"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"A race in setup."}]}}
{"type":"user","message":{"role":"user","content":"<bash-input>git status</bash-input>"}}
{"type":"user","message":{"role":"user","content":"<bash-stdout>On branch x</bash-stdout><bash-stderr></bash-stderr>"}}
{"type":"user","message":{"role":"user","content":"<bash-stderr>fatal: oops</bash-stderr>"}}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ReadTranscript(p)
	if got.LastPrompt != "why does it flake?" || got.LastReply != "A race in setup." {
		t.Errorf("prompt %q, reply %q", got.LastPrompt, got.LastReply)
	}
}

// A name the user gave with /rename wins over Claude's own title, even when
// Claude appends its title again after the rename, as it does.
func TestReadTranscriptPrefersTheUsersNameOverClaudesTitle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	lines := []string{
		`{"type":"ai-title","aiTitle":"Wayfinder worktree harness map"}`,
		`{"type":"custom-title","customTitle":"Old name","sessionId":"s"}`,
		`{"type":"custom-title","customTitle":"wisp tasks, CI and outcomes","sessionId":"s"}`,
		`{"type":"ai-title","aiTitle":"Wayfinder worktree harness map","sessionId":"s"}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info := ReadTranscript(path)
	if info.Title != "wisp tasks, CI and outcomes" || info.Named != "wisp tasks, CI and outcomes" {
		t.Errorf("title = %q, named = %q, want the latest /rename name for both", info.Title, info.Named)
	}
}
