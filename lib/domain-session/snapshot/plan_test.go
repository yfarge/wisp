package snapshot_test

import (
	"testing"

	. "wisp/lib/domain-session/snapshot"
)

func TestPlanPane(t *testing.T) {
	windows := map[string]string{"editor": "nvim .", "claude": "claude", "server": "pnpm dev", "api": "bin/srv --port 3000"}
	resume := &AgentStart{Command: []string{"claude", "--resume", "S", "--model", "opus"}, Cwd: "/wt/sub"}
	fresh := &AgentStart{Command: []string{"claude", "--model", "opus"}, Cwd: "/wt", Fresh: true}
	cases := []struct {
		name   string
		win    string
		pane   Pane
		agent  *AgentStart
		exists func(string) bool
		want   Plan
	}{
		{"agent resumes in its directory", "claude", Pane{Dir: "/wt", Command: "claude --model opus"}, resume, all,
			Plan{Kind: Resume, Command: "claude --resume S --model opus", Dir: "/wt/sub"}},
		{"agent's directory gone: worktree root", "claude", Pane{Dir: "/wt", Command: "claude"}, resume, except("/wt/sub"),
			Plan{Kind: Resume, Command: "claude --resume S --model opus", Dir: "/wt"}},
		{"agent with no directory: the pane's", "claude", Pane{Dir: "/wt/api", Command: "claude"}, &AgentStart{Command: []string{"claude"}}, all,
			Plan{Kind: Resume, Command: "claude", Dir: "/wt/api"}},
		{"a fresh agent starts a new conversation", "claude", Pane{Dir: "/wt", Command: "claude"}, fresh, all,
			Plan{Kind: Fresh, Command: "claude --model opus", Dir: "/wt"}},
		{"no agent: typed", "x", Pane{Dir: "/wt", Command: "aider"}, nil, all,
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
		got := PlanPane(c.win, c.pane, c.agent, "/wt", windows, c.exists)
		if got != c.want {
			t.Errorf("%s: got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

func all(string) bool { return true }

func except(gone string) func(string) bool {
	return func(p string) bool { return p != gone }
}
