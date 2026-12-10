package snapshot_test

import (
	"strings"
	"testing"
	"time"

	"wisp/domain-agent/harness"
	. "wisp/domain-session/snapshot"
)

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
		got := PlanPane(c.win, c.pane, c.rec, "/wt", windows, allow, c.exists, harness.WithoutResume)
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
	p := PlanPane("claude", Pane{Dir: "/wt", Command: "claude"}, recs[0], "/wt", nil, []string{"claude"}, all, harness.WithoutResume)
	if p.Kind != Fresh || strings.Contains(p.Command, "--resume") {
		t.Errorf("the duplicate's plan = %+v, want a fresh agent", p)
	}
}
