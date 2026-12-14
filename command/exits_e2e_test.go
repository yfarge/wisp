package command

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/process"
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
	s.t.Helper()
	if err := os.MkdirAll(s.path("wsstate/ws"), 0o755); err != nil {
		s.t.Fatal(err)
	}
	s.write("wsstate/wisp.moving", "")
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
		prep: func(s *sandbox) { s.write("brief.md", "Do the thing.\n") },
		args: []string{"add", "P", "--repos", "backend", "--brief", "$HOME/brief.md", "--no-attach"},
	},
	{name: "not found: title outside an agent's pane", args: []string{"title", "x"}},
	{name: "usage: older-than", args: []string{"prune", "--older-than", "x"}},
	{name: "conflict: repo's name", args: []string{"add", "backend", "--repos", "backend", "--no-attach"}},
	{name: "conflict: running", args: []string{"rename", "P", "Q"}},
	{
		name: "conflict: folder exists",
		prep: func(s *sandbox) {
			if err := os.Mkdir(s.path("worktrees/Z"), 0o755); err != nil {
				s.t.Fatal(err)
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
			if err := os.MkdirAll(s.path(".claude/settings.json.wisp-tmp"), 0o755); err != nil {
				s.t.Fatal(err)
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
			s.repo("api")
			if err := os.MkdirAll(s.path("worktrees/P/api"), 0o755); err != nil {
				s.t.Fatal(err)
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
		prep: func(s *sandbox) { s.taskWithRun(2, "B", "running", thisTest(s.t)) },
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
	s.t.Helper()
	s.write("setuphome/.config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\nsetup = [\"true\"]\n", s.path("worktrees"))+
		"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	cfg, err := os.ReadFile(s.path(".config/wisp/config.toml"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.write(".config/wisp/config.toml", setupHomeLine+string(cfg))
}

// setupHomeLine is the setup command setupHome gives wispd's config.
const setupHomeLine = "setup = [\"true\"]\n"

// withoutSetup takes setupHome's setup command out of wispd's config, so
// the cases after it add tasks with no setup, as the fixture does.
func withoutSetup(s *sandbox) {
	s.t.Helper()
	cfg, err := os.ReadFile(s.path(".config/wisp/config.toml"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.write(".config/wisp/config.toml", strings.TrimPrefix(string(cfg), setupHomeLine))
}

var setupHomeEnv = []string{"HOME=$HOME/setuphome"}

// latestSetupRun is a prep that makes $SETUP_RUN the newest setup run of
// the task's worktree of repo. Its qid and display id are new in each
// test, so the case's output shows the display id as <display id>.
func latestSetupRun(taskName, repo string) func(s *sandbox) {
	return func(s *sandbox) {
		s.t.Helper()
		st := s.store()
		defer st.Close()
		if err := st.DB.QueryRow(`SELECT r.id, r.display_id FROM setup_run r
			JOIN task_member m ON m.worktree_id = r.worktree_id JOIN task t ON t.id = m.task_id
			JOIN worktree w ON w.id = r.worktree_id
			WHERE t.name = ? AND w.repo_name = ? ORDER BY r.seq DESC LIMIT 1`, taskName, repo).Scan(&s.setupRun, &s.setupRunDisplay); err != nil {
			s.t.Fatalf("%s/%s's latest setup run: %v", taskName, repo, err)
		}
	}
}

// exitSandbox is a sandbox with repos backend and frontend, and a running
// task P with a worktree of each.
func exitSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t, "")
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.home, "add", "P", "--repos", "frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add --repos frontend: %v\n%s", err, out)
	}
	if !s.hasSession("P") {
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
	want := splitExitCases(string(data))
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
				i+1, exitsGolden, len(want), len(got), unifiedDiff(exitsGolden, w, g))
		}
	}
}

// runExitCase runs one case and renders it as the golden file holds it.
func (s *sandbox) runExitCase(c exitCase) string {
	s.t.Helper()
	if c.prep != nil {
		c.prep(s)
	}
	expand := func(words []string) []string {
		out := make([]string, len(words))
		for i, w := range words {
			out[i] = strings.ReplaceAll(w, "$HOME", s.home)
			if s.setupRun != "" {
				out[i] = strings.ReplaceAll(out[i], "$SETUP_RUN", s.setupRun)
			}
		}
		return out
	}
	dir := s.home
	switch c.dir {
	case "", "home":
	default:
		s.t.Fatalf("case %q: unknown dir %q", c.name, c.dir)
	}
	stdout, stderr, code := s.wispSplit(c.name, dir, expand(c.env), c.stdin, expand(c.args)...)

	command := strings.Join(append([]string{"$ wisp"}, c.args...), " ")
	if len(c.env) > 0 {
		command += fmt.Sprintf("   [env: %s]", strings.Join(c.env, " "))
	}
	return s.caseText(c.name, command, code, stdout, stderr)
}

// caseText renders one case as the golden files hold it: its name, the
// command, the exit code, then stdout and stderr, normalised.
func (s *sandbox) caseText(name, command string, code int, stdout, stderr string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "=== %s\n", name)
	b.WriteString(command)
	fmt.Fprintf(&b, "\nexit %d\n", code)
	for _, stream := range []struct{ name, text string }{{"stdout", stdout}, {"stderr", stderr}} {
		fmt.Fprintf(&b, "--- %s\n", stream.name)
		text := s.normalise(stream.text)
		b.WriteString(text)
		// The file marks a stream with no trailing newline, so one that
		// ends in "\n" can be told from one that doesn't.
		if text != "" && !strings.HasSuffix(text, "\n") {
			b.WriteString("\n(no trailing newline)\n")
		}
	}
	return b.String()
}

// normalise replaces what differs between runs and machines: the
// sandbox's home (as /private/tmp/… and /tmp/… on macOS) becomes $HOME,
// the binary's path $WISP, the tmux socket's name $SOCK, and this test's
// pid, as a run's owner, $PID, and the setup run a case's prep named
// (setupRun) <display id>. Longest first, so one never eats part of
// another.
func (s *sandbox) normalise(text string) string {
	pairs := [][2]string{
		{s.home, "$HOME"},
		{strings.TrimPrefix(s.home, "/private"), "$HOME"},
		{s.bin, "$WISP"},
		{strings.TrimPrefix(s.bin, "/private"), "$WISP"},
		{s.sock, "$SOCK"},
		// A run this test owns names it: conflict: a busy task.
		{fmt.Sprintf("(pid %d)", os.Getpid()), "(pid $PID)"},
	}
	if s.setupRunDisplay != "" {
		pairs = append(pairs, [2]string{s.setupRunDisplay, "<display id>"})
	}
	slices.SortStableFunc(pairs, func(a, b [2]string) int { return len(b[0]) - len(a[0]) })
	for _, p := range pairs {
		text = strings.ReplaceAll(text, p[0], p[1])
	}
	return text
}

// splitExitCases splits the golden file into its cases, each starting at
// its "=== " line.
func splitExitCases(data string) []string {
	var cases []string
	for _, line := range strings.SplitAfter(data, "\n") {
		if strings.HasPrefix(line, "=== ") || len(cases) == 0 {
			cases = append(cases, "")
		}
		cases[len(cases)-1] += line
	}
	if len(cases) == 1 && cases[0] == "" {
		return nil
	}
	return cases
}

// unifiedDiff is a line diff of want, from the golden file named file, and
// got: "-" for a line only in want, "+" for one only in got, " " for one in
// both.
func unifiedDiff(file, want, got string) string {
	a, b := strings.SplitAfter(want, "\n"), strings.SplitAfter(got, "\n")
	// lcs[i][j] is the length of the longest common run of a[i:] and b[j:].
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out strings.Builder
	out.WriteString("--- " + file + "\n+++ this build\n")
	line := func(mark, text string) {
		if text == "" {
			return // the empty piece after a final newline
		}
		out.WriteString(mark + strings.TrimSuffix(text, "\n"))
		if !strings.HasSuffix(text, "\n") {
			out.WriteString(" (no trailing newline)")
		}
		out.WriteString("\n")
	}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			line(" ", a[i])
			i, j = i+1, j+1
		case lcs[i+1][j] >= lcs[i][j+1]:
			line("-", a[i])
			i++
		default:
			line("+", b[j])
			j++
		}
	}
	for ; i < len(a); i++ {
		line("-", a[i])
	}
	for ; j < len(b); j++ {
		line("+", b[j])
	}
	return out.String()
}
