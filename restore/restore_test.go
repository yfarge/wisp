package restore

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestClaudeResumeKeepsOnlySessionShapingFlags(t *testing.T) {
	cases := []struct {
		args []string
		want []string
		ok   bool
	}{
		{[]string{"claude"}, []string{"claude", "--resume", "S"}, true},
		{
			[]string{"/Users/me/.local/bin/claude", "--model", "opus", "--continue", "--permission-mode=plan", "--verbose", "fix the bug"},
			[]string{"claude", "--resume", "S", "--model", "opus", "--permission-mode=plan"}, true,
		},
		{
			[]string{"claude", "--resume", "OLD", "--add-dir", "/a", "--add-dir", "/b", "--dangerously-skip-permissions", "--session-id", "X"},
			[]string{"claude", "--resume", "S", "--add-dir", "/a", "--add-dir", "/b", "--dangerously-skip-permissions"}, true,
		},
		{[]string{"claude", "--effort", "high", "--mcp-config", "m.json", "--settings", "s.json", "--plugin-dir", "p"},
			[]string{"claude", "--resume", "S", "--effort", "high", "--mcp-config", "m.json", "--settings", "s.json", "--plugin-dir", "p"}, true},
		{[]string{"claude", "-p", "summarise"}, nil, false},
		{[]string{"claude", "--print", "x"}, nil, false},
	}
	for _, c := range cases {
		got, ok := ClaudeResume(c.args, "S")
		if ok != c.ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("ClaudeResume(%q) = %q, %v; want %q, %v", c.args, got, ok, c.want, c.ok)
		}
	}
}

// -r and --resume take a value only when one follows (with none, claude
// shows its conversation picker), and --add-dir and --mcp-config take
// every value up to the next flag.
func TestClaudeResumeReadsOptionalAndRepeatedValues(t *testing.T) {
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"claude", "-r", "--model", "opus"}, []string{"claude", "--resume", "S", "--model", "opus"}},
		{[]string{"claude", "--resume", "--dangerously-skip-permissions"}, []string{"claude", "--resume", "S", "--dangerously-skip-permissions"}},
		{[]string{"claude", "-r", "OLD", "--model", "opus"}, []string{"claude", "--resume", "S", "--model", "opus"}},
		{[]string{"claude", "--add-dir", "/a", "/b", "--model", "opus"}, []string{"claude", "--resume", "S", "--add-dir", "/a", "/b", "--model", "opus"}},
		{[]string{"claude", "--mcp-config", "a.json", "b.json"}, []string{"claude", "--resume", "S", "--mcp-config", "a.json", "b.json"}},
	}
	for _, c := range cases {
		if got, _ := ClaudeResume(c.args, "S"); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ClaudeResume(%q) = %q; want %q", c.args, got, c.want)
		}
	}
}

func TestWithoutResumeDropsTheResume(t *testing.T) {
	got := WithoutResume([]string{"claude", "--resume", "S", "--model", "opus"})
	if !reflect.DeepEqual(got, []string{"claude", "--model", "opus"}) {
		t.Errorf("WithoutResume = %q", got)
	}
}

func TestForegroundCommand(t *testing.T) {
	procs := []Proc{
		{PID: 10, PPID: 1, Stat: "Ss", Args: "-zsh"},
		{PID: 11, PPID: 10, Stat: "S+", Args: "nvim ."},
		{PID: 20, PPID: 1, Stat: "Ss+", Args: "-zsh"},
		{PID: 30, PPID: 1, Stat: "Ss", Args: "-zsh"},
		{PID: 31, PPID: 30, Stat: "S", Args: "sleep 100"}, // background job
		{PID: 32, PPID: 30, Stat: "S+", Args: "pnpm dev"},
		{PID: 33, PPID: 32, Stat: "S+", Args: "node server.js"},
	}
	for pid, want := range map[int]string{10: "nvim .", 20: "", 30: "pnpm dev", 99: ""} {
		if got := ForegroundCommand(pid, procs); got != want {
			t.Errorf("ForegroundCommand(%d) = %q, want %q", pid, got, want)
		}
	}
}

func TestPlanPane(t *testing.T) {
	allow := []string{"claude", "omp"}
	windows := map[string]string{"editor": "nvim .", "claude": "claude", "server": "pnpm dev", "api": "bin/srv --port 3000"}
	resume := &Record{Command: []string{"claude", "--resume", "S", "--model", "opus"}, Cwd: "/wt/sub"}
	cases := []struct {
		name   string
		win    string
		pane   Pane
		rec    *Record
		exists func(string) bool
		want   Plan
	}{
		{"agent resumes in its directory", "claude", Pane{Dir: "/wt", Command: "claude --model opus"}, resume, all,
			Plan{Kind: Resume, Command: "claude --resume S --model opus", Dir: "/wt/sub"}},
		{"agent's directory gone: worktree root", "claude", Pane{Dir: "/wt", Command: "claude"}, resume, except("/wt/sub"),
			Plan{Kind: Resume, Command: "claude --resume S --model opus", Dir: "/wt"}},
		{"transcript gone: fresh with its flags", "claude", Pane{Dir: "/wt", Command: "claude"}, &Record{Command: resume.Command, Cwd: "/wt", TranscriptGone: true}, all,
			Plan{Kind: Fresh, Command: "claude --model opus", Dir: "/wt"}},
		{"tried before: not again", "claude", Pane{Dir: "/wt", Command: "claude"}, &Record{Command: resume.Command, Cwd: "/wt", Tried: true}, all,
			Plan{Kind: Fresh, Command: "claude --model opus", Dir: "/wt"}},
		{"not on the allow list: typed", "x", Pane{Dir: "/wt", Command: "aider"}, &Record{Command: []string{"aider", "--restore"}, Cwd: "/wt"}, all,
			Plan{Kind: Type, Command: "aider", Dir: "/wt"}},
		{"a [[windows]] command runs again", "editor", Pane{Dir: "/wt", Command: "nvim ."}, nil, all,
			Plan{Kind: Run, Command: "nvim .", Dir: "/wt"}},
		{"one started by node (pnpm) runs again, as configured", "server", Pane{Dir: "/wt", Command: "node /Users/u/.local/share/mise/installs/node/24.22.2/bin/pnpm dev"}, nil, all,
			Plan{Kind: Run, Command: "pnpm dev", Dir: "/wt"}},
		{"a script run by its shebang runs again", "api", Pane{Dir: "/wt", Command: "/bin/sh /wt/bin/srv --port 3000"}, nil, all,
			Plan{Kind: Run, Command: "bin/srv --port 3000", Dir: "/wt"}},
		{"the same program with other arguments is typed", "server", Pane{Dir: "/wt", Command: "node /x/bin/pnpm test"}, nil, all,
			Plan{Kind: Type, Command: "node /x/bin/pnpm test", Dir: "/wt"}},
		{"anything else is typed, not run", "shell", Pane{Dir: "/wt/api", Command: "pnpm dev"}, nil, all,
			Plan{Kind: Type, Command: "pnpm dev", Dir: "/wt/api"}},
		{"a shell stays a shell", "shell", Pane{Dir: "/wt", Command: ""}, nil, all,
			Plan{Kind: Shell, Dir: "/wt"}},
		{"its directory gone: worktree root", "shell", Pane{Dir: "/wt/gone", Command: ""}, nil, except("/wt/gone"),
			Plan{Kind: Shell, Dir: "/wt"}},
	}
	for _, c := range cases {
		got := PlanPane(c.win, c.pane, c.rec, "/wt", windows, allow, c.exists)
		if got != c.want {
			t.Errorf("%s: got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

func all(string) bool { return true }

func except(gone string) func(string) bool {
	return func(p string) bool { return p != gone }
}

func TestOneConversationResumesInOnePane(t *testing.T) {
	now := time.Now()
	recs := []*Record{
		{PaneID: "a", SessionID: "S", Command: []string{"claude", "--resume", "S"}, Active: now.Add(-time.Hour)},
		{PaneID: "b", SessionID: "S", Command: []string{"claude", "--resume", "S"}, Active: now},
		{PaneID: "c", SessionID: "T", Command: []string{"claude", "--resume", "T"}, Active: now},
	}
	Dedupe(recs)
	if !recs[0].Duplicate || recs[1].Duplicate || recs[2].Duplicate {
		t.Errorf("duplicates = %v %v %v, want only the older pane on S", recs[0].Duplicate, recs[1].Duplicate, recs[2].Duplicate)
	}
	p := PlanPane("claude", Pane{Dir: "/wt", Command: "claude"}, recs[0], "/wt", nil, []string{"claude"}, all)
	if p.Kind != Fresh || strings.Contains(p.Command, "--resume") {
		t.Errorf("the duplicate's plan = %+v, want a fresh agent", p)
	}
}

func TestSnapshotsEqualIgnoringWhenTaken(t *testing.T) {
	a := Snapshot{Server: "1", Windows: []Window{{Name: "w", Layout: "l", Panes: []Pane{{ID: "p", Dir: "/d"}}}}, Activity: time.Unix(1, 0)}
	b := a
	b.Activity = time.Unix(2, 0)
	if !a.Same(b) {
		t.Error("snapshots differing only in activity aren't the same")
	}
	b.Windows = []Window{{Name: "w2", Layout: "l", Panes: []Pane{{ID: "p", Dir: "/d"}}}}
	if a.Same(b) {
		t.Error("a renamed window went unnoticed")
	}
}

func TestLayoutSizeReadsBothLayoutFormats(t *testing.T) {
	cases := map[string][2]int{
		"b25d,200x60,0,0,1":                                      {200, 60},
		"5a1c,120x40,0,0{60x40,0,0,1,59x40,61,0,2}":              {120, 40},
		`{"V":2,"L":{"t":"h","w":80,"h":24,"x":0,"y":0,"c":[]}}`: {80, 24},
		"":        {0, 0},
		"garbage": {0, 0},
	}
	for layout, want := range cases {
		if w, h := LayoutSize(layout); w != want[0] || h != want[1] {
			t.Errorf("LayoutSize(%q) = %d, %d; want %d, %d", layout, w, h, want[0], want[1])
		}
	}
}

func TestAgentArgsAreTheNearestClaudeAboveTheHook(t *testing.T) {
	procs := []Proc{
		{PID: 10, PPID: 1, Args: "-zsh"},
		{PID: 20, PPID: 10, Args: "bash ./nightly.sh"},
		{PID: 30, PPID: 20, Args: "node /opt/homebrew/bin/claude -p summarise"},
		{PID: 40, PPID: 30, Args: "/bin/sh -c ws hook claude SessionStart"},
		{PID: 50, PPID: 10, Args: "claude --model opus"},
		{PID: 60, PPID: 50, Args: "/bin/sh -c ws hook claude SessionStart"},
	}
	owner, args := AgentArgs(40, 10, procs)
	if owner != 20 || strings.Join(args, " ") != "node /opt/homebrew/bin/claude -p summarise" {
		t.Errorf("from a script: owner %d, args %q", owner, args)
	}
	owner, args = AgentArgs(60, 10, procs)
	if owner != 50 || strings.Join(args, " ") != "claude --model opus" {
		t.Errorf("from a pane's claude: owner %d, args %q", owner, args)
	}
	if owner, _ := AgentArgs(60, 99, procs); owner != 0 {
		t.Errorf("not under the pane: owner %d, want 0", owner)
	}
}

func TestUnderPrintRunLooksAtTheNearestClaude(t *testing.T) {
	procs := []Proc{
		{PID: 10, PPID: 1, Args: "-zsh"},
		{PID: 50, PPID: 10, Args: "claude --model opus"},
		{PID: 60, PPID: 50, Args: "/bin/sh -c ws hook claude Stop"},
		{PID: 70, PPID: 50, Args: "bash -c claude -p summarise"},
		{PID: 80, PPID: 70, Args: "node /opt/homebrew/bin/claude -p summarise"},
		{PID: 90, PPID: 80, Args: "/bin/sh -c ws hook claude Stop"},
		{PID: 100, PPID: 10, Args: "claude --print hi"},
	}
	for from, want := range map[int]bool{60: false, 90: true, 100: true, 10: false, 999: false} {
		if got := UnderPrintRun(from, procs); got != want {
			t.Errorf("UnderPrintRun(%d) = %v, want %v", from, got, want)
		}
	}
}

// Claudes started before the hooks: the 5-second check builds their resume
// command from the running process's command line.
func TestClaudeResumeFromARunningClaudesCommandLine(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"claude", "--permission-mode=auto"}, "claude --resume s1 --permission-mode=auto"},
		{[]string{"claude", "--resume"}, "claude --resume s1"}, // the conversation picker
		{[]string{"claude", "--resume", "old"}, "claude --resume s1"},
		{[]string{"claude", "-c"}, "claude --resume s1"},
	}
	for _, c := range cases {
		got, ok := ClaudeResume(c.args, "s1")
		if !ok || strings.Join(got, " ") != c.want {
			t.Errorf("ClaudeResume(%v) = %v, %v; want %s", c.args, got, ok, c.want)
		}
	}
}
