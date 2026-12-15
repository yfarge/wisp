package e2e

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"

	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/process"
	"wisp/lib/testkit"
)

// exits.golden pins what every exit path prints, and its exit code. It
// was first written from the a1fbdd7 build (456e330 and ff21a29). Since
// then only a Decision's commit writes it again, from this build: it
// removes the file, runs this test with -update-exits, and checks that
// git diff shows only the cases the Decision names. Any other diff is a
// bug in the change, not a reason to update the file.

var updateExits = flag.Bool("update-exits", false, "write testdata/exits.golden from this build, once the file is removed: only in a Decision's commit")

const exitsGolden = "testdata/exits.golden"

type exitCase struct {
	name  string
	dir   string   // "" or "home": the sandbox's home
	env   []string // added to the sandbox's; it and args may name $HOME, which the test expands
	stdin string
	prep  func(s *sandbox) // run before this case only; nil for none
	args  []string
}

// wsMoveFails is the state of a ws move that can't finish: the old ws
// folder is there, and the file wisp.moving stands where the move makes a
// folder.
func wsMoveFails(s *sandbox) {
	s.T.Helper()
	if err := os.MkdirAll(s.Path("wsstate/ws"), 0o755); err != nil {
		s.T.Fatal(err)
	}
	s.Write("wsstate/wisp.moving", "")
}

var wsMoveEnv = []string{"XDG_STATE_HOME=$HOME/wsstate"}

var exitCases = []exitCase{
	{name: "usage add", dir: "home", args: []string{"add"}},
	{name: "usage remove", args: []string{"remove"}},
	{name: "usage archive", args: []string{"archive", "a", "b"}},
	{name: "usage rename", args: []string{"rename", "x"}},
	{name: "usage resume", args: []string{"resume"}},
	{name: "usage list", args: []string{"list", "x"}},
	{name: "usage info", args: []string{"info", "a", "b"}},
	{name: "usage about", args: []string{"about"}},
	{name: "usage done", args: []string{"done"}},
	{name: "usage title", args: []string{"title"}},
	{name: "usage pick", args: []string{"pick", "x"}},
	{name: "usage setup", args: []string{"setup", "--bogus"}},
	{name: "usage pane", args: []string{"pane"}},
	{name: "usage set-resume", args: []string{"pane", "set-resume", "--pid"}},
	{name: "usage hook", args: []string{"hook"}},
	{name: "usage explain", args: []string{"explain"}},
	{name: "usage install-hooks", args: []string{"install-hooks", "--bogus"}},
	{name: "usage import", args: []string{"import", "--bogus"}},
	{name: "usage migrate", args: []string{"migrate", "--bogus"}},
	{name: "usage db", args: []string{"db"}},
	{name: "usage completion", args: []string{"completion", "fish"}},
	{name: "usage prune", args: []string{"prune", "x"}},
	{name: "no arguments"},
	{name: "help", args: []string{"help"}},
	{name: "unknown command", args: []string{"bogus"}},
	{name: "not found: task", args: []string{"info", "nosuch"}},
	{name: "not found: archive", args: []string{"archive", "nosuch"}},
	{name: "not found: remove", args: []string{"remove", "nosuch"}},
	{name: "not found: worktree", args: []string{"info", "P/nosuch"}},
	{name: "not found: not in a task", dir: "home", args: []string{"done", "x"}},
	{name: "not found: explain", args: []string{"explain", "nosuch"}},
	{name: "not found: resume", args: []string{"resume", "nosuch"}},
	{name: "not found: pane", args: []string{"pane", "status", "working"}}, // the sandbox has no TMUX_PANE
	{name: "not found: title's pane", env: asAgent(nil), args: []string{"title", "x"}},
	{name: "usage: archive a worktree", args: []string{"archive", "P/backend"}},
	{name: "usage: more than one worktree", args: []string{"setup", "--wait", "P"}},
	{
		name: "usage: brief for an existing task",
		prep: func(s *sandbox) { s.Write("brief.md", "Do the thing.\n") },
		args: []string{"add", "P", "--repos", "backend", "--brief", "$HOME/brief.md", "--no-attach"},
	},
	{name: "not found: title outside an agent's pane", args: []string{"title", "x"}},
	{name: "usage: older-than", args: []string{"prune", "--older-than", "x"}},
	{name: "conflict: repo's name", args: []string{"add", "backend", "--repos", "backend", "--no-attach"}},
	{name: "conflict: running", args: []string{"rename", "P", "Q"}},
	{
		name: "conflict: folder exists",
		prep: func(s *sandbox) {
			if err := os.Mkdir(s.Path("worktrees/Z"), 0o755); err != nil {
				s.T.Fatal(err)
			}
		},
		args: []string{"add", "Z", "--repos", "backend", "--no-attach"},
	},
	{name: "refused: migrate", env: asAgent(nil), args: []string{"migrate"}},
	{name: "refused: import", env: asAgent(nil), args: []string{"import"}},
	{name: "refused: db restore", env: asAgent(nil), args: []string{"db", "restore"}},
	{name: "refused: pick", env: asAgent(nil), args: []string{"pick"}},
	{name: "refused: jump", env: asAgent(nil), args: []string{"jump"}},
	{name: "refused: install-hooks", env: asAgent(nil), args: []string{"install-hooks"}},
	{name: "refused: force", env: asAgent(nil), args: []string{"remove", "P", "--force"}},
	// No pane, so the agent's scope is empty.
	{name: "refused: archive own scope", env: asAgent(nil), args: []string{"archive", "P"}},
	{name: "hook: no pane", stdin: "{}", args: []string{"hook", "claude", "Stop"}},
	{name: "router: not JSON", stdin: "not json", args: []string{"_hook", "PreToolUse"}},
	{name: "pane register: no pane", args: []string{"pane", "register"}},
	{name: "status-line", args: []string{"status-line"}},
	{name: "daemon usage", args: []string{"daemon", "bogus"}},
	{
		name: "install-hooks fails after trusting",
		prep: func(s *sandbox) {
			if err := os.MkdirAll(s.Path(".claude/settings.json.wisp-tmp"), 0o755); err != nil {
				s.T.Fatal(err)
			}
		},
		args: []string{"install-hooks"},
	},
	// The background rows come first, so that one that left state behind
	// would change the foreground row's output.
	{name: "ws move fails: background", env: wsMoveEnv, prep: wsMoveFails, args: []string{"status-line"}},
	{name: "ws move fails: hook", env: wsMoveEnv, prep: wsMoveFails, stdin: "{}", args: []string{"hook", "claude", "Stop"}},
	{name: "ws move fails: foreground", env: wsMoveEnv, prep: wsMoveFails, args: []string{"list"}},

	// Added later, after the rows above, so they can't change them.
	{name: "not found: set-resume's pane", args: []string{"pane", "set-resume", "--clear"}}, // the sandbox has no TMUX_PANE
	// P's panes are recorded, under ids made at random: a tmux pane id
	// wisp never recorded reaches the same exit.
	{name: "not found: no panes recorded", args: []string{"explain", "%999"}},
	{name: "usage: rename to an invalid name", args: []string{"rename", "P", "bad.name"}},
	{name: "usage: rename a worktree", args: []string{"rename", "P/backend", "Q"}},
	{name: "conflict: rename to its own name", args: []string{"rename", "P", "P"}},
	{name: "usage: add an invalid name", args: []string{"add", "bad.name", "--repos", "backend", "--no-attach"}},
	{
		name: "conflict: worktree folder exists",
		prep: func(s *sandbox) {
			s.Repo("api")
			if err := os.MkdirAll(s.Path("worktrees/P/api"), 0o755); err != nil {
				s.T.Fatal(err)
			}
		},
		args: []string{"add", "P", "--repos", "api", "--no-attach"},
	},
	// wisp workflow (Decision 23).
	{name: "usage workflow", args: []string{"workflow"}},
	{name: "not found: run", args: []string{"workflow", "show", "nosuch"}},
	{name: "refused: workflow abandon", env: asAgent(nil), args: []string{"workflow", "cancel", "--abandon", "x"}},
	// The fixture configures no setup, so no setup run exists. With a
	// second home whose config has one, wisp setup starts a run for
	// P/backend in its setup window; a setup window for P/frontend then
	// can't run it. These come last: the window runs on after its case.
	{name: "setup: start a run", env: setupHomeEnv, prep: setupHome, args: []string{"setup", "P/backend"}},
	{name: "usage: another worktree's setup run", prep: func(s *sandbox) { withoutSetup(s); latestSetupRun("P", "backend")(s) },
		args: []string{"_setup", "$SETUP_RUN", "P/frontend"}},
	// A task's unfinished run holds it (Decisions 14, 22 and 29). Each case
	// makes a task of its own, with backend, for its run, and comes after
	// the rest, which its task and run would change. The busy run's owner
	// is this test, which runs on past the case.
	{
		name: "parked: add to a task with a parked run",
		prep: func(s *sandbox) { s.taskWithRun(1, "K", "parked", run.Owner{}) },
		args: []string{"add", "K", "--repos", "frontend", "--no-attach"},
	},
	{
		name: "conflict: a busy task",
		prep: func(s *sandbox) { s.taskWithRun(2, "B", "running", thisTest(s.T)) },
		args: []string{"add", "B", "--repos", "frontend", "--no-attach"},
	},
}

// thisTest is this test process as a run's owner, alive while it runs.
func thisTest(t *testing.T) run.Owner {
	t.Helper()
	started, err := process.Started(os.Getpid())
	if err != nil || started == "" {
		t.Fatalf("this process's start time: %q, %v", started, err)
	}
	return run.Owner{PID: os.Getpid(), Started: started}
}

// setupHome writes a second home, $HOME/setuphome, whose config is the
// fixture's with a setup command, which wisp setup runs as. wispd, which
// starts the run, reads its own config, the fixture's: it gets the setup
// command too, until withoutSetup takes it away.
func setupHome(s *sandbox) {
	s.T.Helper()
	s.Write("setuphome/.config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\nsetup = [\"true\"]\n", s.Path("worktrees"))+
		"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	cfg, err := os.ReadFile(s.Path(".config/wisp/config.toml"))
	if err != nil {
		s.T.Fatal(err)
	}
	s.Write(".config/wisp/config.toml", setupHomeLine+string(cfg))
}

// setupHomeLine is the setup command setupHome gives wispd's config.
const setupHomeLine = "setup = [\"true\"]\n"

// withoutSetup takes setupHome's setup command out of wispd's config, so
// the cases after it add tasks with no setup, as the fixture does.
func withoutSetup(s *sandbox) {
	s.T.Helper()
	cfg, err := os.ReadFile(s.Path(".config/wisp/config.toml"))
	if err != nil {
		s.T.Fatal(err)
	}
	s.Write(".config/wisp/config.toml", strings.TrimPrefix(string(cfg), setupHomeLine))
}

var setupHomeEnv = []string{"HOME=$HOME/setuphome"}

// latestSetupRun is a prep that makes $SETUP_RUN the newest setup run of
// the task's worktree of repo. Its qid and display id are new in each
// test, so the case's output shows the display id as <display id>.
func latestSetupRun(taskName, repo string) func(s *sandbox) {
	return func(s *sandbox) {
		s.T.Helper()
		st := s.store()
		defer st.Close()
		if err := st.DB.QueryRow(`SELECT r.id, r.display_id FROM setup_run r
			JOIN task_member m ON m.worktree_id = r.worktree_id JOIN task t ON t.id = m.task_id
			JOIN worktree w ON w.id = r.worktree_id
			WHERE t.name = ? AND w.repo_name = ? ORDER BY r.seq DESC LIMIT 1`, taskName, repo).Scan(&s.SetupRun, &s.SetupRunDisplay); err != nil {
			s.T.Fatalf("%s/%s's latest setup run: %v", taskName, repo, err)
		}
	}
}

// exitSandbox is a sandbox with repos backend and frontend, and a running
// task P with a worktree of each.
func exitSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t, "")
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if out, err := s.Wisp(s.Home, "add", "P", "--repos", "frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add --repos frontend: %v\n%s", err, out)
	}
	if !s.HasSession("P") {
		t.Fatal("P's session isn't running")
	}
	return s
}

func TestExitsMatchTheGoldenFile(t *testing.T) {
	s := exitSandbox(t)
	var got []string
	for _, c := range exitCases {
		got = append(got, s.runExitCase(c))
	}

	if *updateExits {
		// Refuse to overwrite: a Decision's commit removes the file and
		// writes it again, so a stray -update-exits can't change it.
		if _, err := os.Stat(exitsGolden); err == nil {
			t.Fatalf("%s exists: remove it first, and only in a Decision's commit; any other diff is a bug in the change", exitsGolden)
		}
		if err := os.WriteFile(exitsGolden, []byte(strings.Join(got, "")), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	data, err := os.ReadFile(exitsGolden)
	if errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s: no such file", exitsGolden)
	}
	if err != nil {
		t.Fatal(err)
	}
	want := testkit.SplitExitCases(string(data))
	for i := range max(len(got), len(want)) {
		var g, w string
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if g != w {
			t.Fatalf("case %d differs from %s (want %d cases, got %d):\n%s",
				i+1, exitsGolden, len(want), len(got), testkit.UnifiedDiff(exitsGolden, w, g))
		}
	}
}

// runExitCase runs one case and renders it as the golden file holds it.
func (s *sandbox) runExitCase(c exitCase) string {
	s.T.Helper()
	if c.prep != nil {
		c.prep(s)
	}
	expand := func(words []string) []string {
		out := make([]string, len(words))
		for i, w := range words {
			out[i] = strings.ReplaceAll(w, "$HOME", s.Home)
			if s.SetupRun != "" {
				out[i] = strings.ReplaceAll(out[i], "$SETUP_RUN", s.SetupRun)
			}
		}
		return out
	}
	dir := s.Home
	switch c.dir {
	case "", "home":
	default:
		s.T.Fatalf("case %q: unknown dir %q", c.name, c.dir)
	}
	stdout, stderr, code := s.WispSplit(c.name, dir, expand(c.env), c.stdin, expand(c.args)...)

	command := strings.Join(append([]string{"$ wisp"}, c.args...), " ")
	if len(c.env) > 0 {
		command += fmt.Sprintf("   [env: %s]", strings.Join(c.env, " "))
	}
	return s.CaseText(c.name, command, code, stdout, stderr)
}
