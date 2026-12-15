package command

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// reads.golden pins what wisp list and wisp info show for one fixture of
// tasks in every state, and picker.golden what the picker shows for it.
// They were one file, written from the c3adde7 build in Task 94, until
// stage 9 split its cases between them, each case as it was. After that
// each changes only in a commit that makes one of the composer's visible
// changes, stage 5's Decisions 9–14, stage 6's Decision 28 or stage 3f's
// revised Decision 12 (the picker's sub tasks), and only in the cases that
// Decision names: any other diff in it is a bug in the change.
//
// Every time the fixture records is fixed, or set relative to fixNow, the
// minute the fixture starts. Ages, which only the picker draws, come from
// relative times; dates, which only list and info print, from fixed ones.
// So the file is the same on every run and on every day. The one exception
// is Q's done mark: the picker shows its age and info its date, so it is
// relative, and the file holds its date as $DONE_AT.
//
// Decision 28's cases, named "runs: …", come last, from a second sandbox
// of their own (runsFixture), so the first fixture's cases stay as they
// were (stage 6 preflight finding 6).

var updateReads = flag.Bool("update-reads", false, "write testdata/reads.golden from this build: only in a Decision's commit")

const readsGolden = "testdata/reads.golden"

var updatePicker = flag.Bool("update-picker", false, "write testdata/picker.golden from this build: only in a Decision's commit")

const pickerGolden = "testdata/picker.golden"

// The picker's frames are drawn at this size.
const pickerWidth, pickerHeight = 160, 50

// fixedCreated is every worktree's created_at, which info prints as a date.
var fixedCreated = time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)

// readSandbox is a sandbox with repos backend and frontend whose commands
// print dates in UTC.
func readSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t, "")
	s.Env = append(s.Env, "TZ=UTC")
	s.Repo("backend")
	s.Repo("frontend")
	return s
}

// readsFixture builds the tasks the golden file shows, and returns the
// time their ages are drawn against.
func readsFixture(t *testing.T, s *sandbox) (fixNow time.Time) {
	t.Helper()
	fixNow = time.Now().Truncate(time.Minute)
	ago := func(d time.Duration) string { return sqlite.Stamp(fixNow.Add(-d)) }
	fixed := func(hour, minute, sec int) string {
		return sqlite.Stamp(time.Date(2026, 11, 1, hour, minute, sec, 0, time.UTC))
	}
	add := func(dir string, args ...string) {
		t.Helper()
		if out, err := s.Wisp(dir, append([]string{"add"}, append(args, "--no-attach")...)...); err != nil {
			t.Fatalf("wisp add %v: %v\n%s", args, err, out)
		}
	}
	window := func(task string) string {
		t.Helper()
		return s.Tmux("display-message", "-p", "-t", "="+task+":", "#{window_id}")
	}
	stop := func(task string) { s.Tmux("kill-session", "-t", "="+task+":") }
	commitAt := func(task, repo string, d time.Duration) { t.Helper(); commitIn(t, s, task, repo, fixNow.Add(-d)) }

	add(s.Path("src/backend"), "P", "--about", "ship the importer")
	add(s.Home, "P", "--repos", "frontend")
	add(s.Home, "Q", "--repos", "backend")
	add(s.Home, "S", "--repos", "backend")
	for _, name := range []string{"R", "D", "G", "I", "A"} {
		add(s.Home, name, "--repos", "backend")
	}
	add(s.Home, "M", "--repos", "backend,frontend")
	if out, err := s.Wisp(s.Home, "archive", "A"); err != nil {
		t.Fatalf("wisp archive A: %v\n%s", err, out)
	}
	pWindow, qWindow, rWindow := window("P"), window("Q"), window("R")
	for _, name := range []string{"R", "D", "G", "I", "M"} {
		stop(name)
	}
	if err := os.RemoveAll(s.Path("worktrees/G")); err != nil {
		t.Fatal(err)
	}
	// S's setup window is open, with its latest run unfinished: setup
	// running.
	s.Tmux("new-window", "-d", "-t", "=S:", "-n", "backend:setup")

	// HEAD commits, which the picker reads for a task with no session.
	commitAt("R", "backend", 48*time.Hour)
	commitAt("D", "backend", 40*24*time.Hour)
	commitAt("M", "backend", 24*time.Hour)
	commitAt("M", "frontend", 40*24*time.Hour)
	commitAt("A", "backend", 3*24*time.Hour)
	commitAt("I", "backend", 6*24*time.Hour)

	worktreeOf := `(SELECT m.worktree_id FROM task_member m JOIN task t ON t.id = m.task_id
		JOIN worktree w ON w.id = m.worktree_id WHERE t.name = ? AND w.repo_name = ?)`
	taskID := `(SELECT id FROM task WHERE name = ?)`
	sessionID := `(SELECT id FROM session WHERE tmux_name = ?)`

	// The old layout's record: a task named repo/name whose folder is its
	// worktree's path, outside the tasks folder, as tasktest.MustAddOldLayout
	// records it. Its folder is gone.
	oldTask, oldWorktree := "qid::task:01937000-0000-7000-8000-0000000000a1", "qid::worktree:01937000-0000-7000-8000-0000000000a1"
	oldPath := s.Path("old/backend/old")
	s.SQL(`INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, 'backend/old', ?, ?)`,
		oldTask, qid.Qid(oldTask).DisplayID(), oldPath, sqlite.Stamp(fixedCreated))
	s.SQL(`INSERT INTO worktree (id, display_id, repo, repo_name, name, path, archived, adopted, missing, created_at)
		SELECT ?, ?, repo, repo_name, 'old', ?, 0, 0, 0, ? FROM worktree WHERE id = `+worktreeOf,
		oldWorktree, qid.Qid(oldWorktree).DisplayID(), oldPath, sqlite.Stamp(fixedCreated), "P", "backend")
	s.SQL(`INSERT INTO task_member (worktree_id, task_id) VALUES (?, ?)`, oldWorktree, oldTask)

	// Every worktree was created at one fixed time, and was last active a
	// while before fixNow, so no age is drawn from created_at.
	s.SQL(`UPDATE worktree SET created_at = ?`, sqlite.Stamp(fixedCreated))
	for _, a := range []struct {
		task, repo string
		ago        time.Duration
	}{
		{"P", "backend", 30 * time.Minute}, {"P", "frontend", 45 * time.Minute},
		{"Q", "backend", 2 * time.Hour},
		{"S", "backend", 7 * time.Minute},
		{"R", "backend", 48 * time.Hour},
		{"D", "backend", 40 * 24 * time.Hour},
		{"M", "backend", 40 * 24 * time.Hour}, {"M", "frontend", 40 * 24 * time.Hour},
		{"A", "backend", 3 * 24 * time.Hour},
		{"G", "backend", 5 * 24 * time.Hour},
		{"I", "backend", 6 * 24 * time.Hour},
		{"backend/old", "backend", 9 * 24 * time.Hour},
	} {
		s.SQL(`UPDATE worktree SET last_activity_at = ? WHERE id = `+worktreeOf, ago(a.ago), a.task, a.repo)
	}
	s.SQL(`UPDATE worktree SET archived = 1 WHERE id = `+worktreeOf, "M", "backend")
	s.SQL(`UPDATE worktree SET missing = 1 WHERE id = `+worktreeOf, "I", "backend")
	s.SQL(`INSERT INTO port_block (task_id, number, assigned_at) VALUES (`+taskID+`, 3, ?)`, "P", fixed(10, 1, 0))
	s.SQL(`UPDATE task SET parent_id = `+taskID+`, done_reason = 'merged', done_at = ? WHERE name = 'Q'`, "P", ago(3*time.Hour))

	// Panes, in the order they were registered, each with its agent, its
	// status and its conversation.
	ids := func(entity string, n int) (string, string) {
		id := fmt.Sprintf("qid::%s:01937000-0000-7000-8000-%012d", entity, n)
		return id, qid.Qid(id).DisplayID()
	}
	addPane := func(n int, task, window string) string {
		t.Helper()
		id, display := ids("pane", n)
		s.SQL(`INSERT INTO pane (id, display_id, session_id, tmux_pane, window, created_at) VALUES (?, ?, `+sessionID+`, ?, ?, ?)`,
			id, display, task, fmt.Sprintf("%%%d", n), window, fixed(10, 0, n))
		return id
	}
	addAgent := func(n int, task, window, state, reason string, since time.Duration) string {
		t.Helper()
		pane := addPane(n, task, window)
		id, display := ids("agent", n)
		s.SQL(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at) VALUES (?, ?, `+taskID+`, ?, 'claude', ?)`,
			id, display, task, pane, fixed(10, 0, n))
		s.SQL(`INSERT INTO status (agent_id, status, reason, since) VALUES (?, ?, NULLIF(?, ''), ?)`, id, state, reason, ago(since))
		return id
	}
	addAgent(90, "P", pWindow, "working", "", 5*time.Minute)
	a91 := addAgent(91, "P", pWindow, "needs_you", "approval", 20*time.Minute)
	s.SQL(`INSERT INTO conversation (agent_id, session_id, name, recap, recap_at, started_at) VALUES (?, 'conversation-91', 'fix the parser', ?, ?, ?)`,
		a91, "Found the parser drops the last field of a quoted row; the fix is ready and wants approval to run the importer's tests.",
		ago(10*time.Minute), fixed(10, 0, 91))
	p92 := addPane(92, "P", pWindow)
	a93 := addAgent(93, "Q", qWindow, "done", "", time.Hour)
	s.SQL(`INSERT INTO conversation (agent_id, session_id, name, started_at) VALUES (?, 'conversation-93', 'write the tests', ?)`,
		a93, fixed(10, 0, 93))
	addAgent(94, "R", rWindow, "done", "", 48*time.Hour) // left over: R has no session

	// Setup runs, with fixed times and logs. P's backend succeeded in the
	// setup window %92; its frontend failed. S's latest run is unfinished,
	// and its earlier success hashed lockfiles its worktree doesn't have:
	// stale.
	logPath := func(task, repo, started string) string {
		return s.Path(fmt.Sprintf("state/wisp/logs/setup-%s--%s-20261101-%s-fixedlog.log", repo, task, started))
	}
	// Each run's id is a setup run's qid; its seq is the order they began.
	runN := 0
	run := func() []any {
		runN++
		id := qidtest.ID[qid.SetupRun](uint64(runN))
		return []any{string(id), id.DisplayID(), runN}
	}
	const runCols = "id, display_id, seq, "
	s.SQL(`INSERT INTO setup_run (`+runCols+`worktree_id, started_at, finished_at, exit_code, log_path, lockfile_hashes, pane_id)
		VALUES (?, ?, ?, `+worktreeOf+`, ?, ?, 0, ?, '{}', ?)`, append(run(), "P", "backend", fixed(10, 1, 0), fixed(10, 1, 42), logPath("P", "backend", "100100"), p92)...)
	s.SQL(`INSERT INTO setup_run (`+runCols+`worktree_id, started_at, finished_at, exit_code, log_path)
		VALUES (?, ?, ?, `+worktreeOf+`, ?, ?, 2, ?)`, append(run(), "P", "frontend", fixed(10, 2, 0), fixed(10, 2, 9), logPath("P", "frontend", "100200"))...)
	s.SQL(`INSERT INTO setup_run (`+runCols+`worktree_id, started_at, finished_at, exit_code, log_path, lockfile_hashes)
		VALUES (?, ?, ?, `+worktreeOf+`, ?, ?, 0, ?, ?)`, append(run(), "S", "backend", fixed(10, 3, 0), fixed(10, 3, 30), logPath("S", "backend", "100300"),
		`{"pnpm-lock.yaml":"`+strings.Repeat("0", 64)+`"}`)...)
	s.SQL(`INSERT INTO setup_run (`+runCols+`worktree_id, started_at, log_path) VALUES (?, ?, ?, `+worktreeOf+`, ?, ?)`,
		append(run(), "S", "backend", fixed(10, 5, 0), logPath("S", "backend", "100500"))...)
	return fixNow
}

// commitIn makes an empty commit in the task's worktree of repo, made at
// at.
func commitIn(t *testing.T, s *sandbox, task, repo string, at time.Time) {
	t.Helper()
	stamp := at.UTC().Format(time.RFC3339)
	cmd := exec.Command("git", "commit", "-q", "--allow-empty", "-m", "work")
	cmd.Dir = s.Path(filepath.Join("worktrees", task, repo))
	cmd.Env = append(slices.Clone(s.Env), "GIT_COMMITTER_DATE="+stamp, "GIT_AUTHOR_DATE="+stamp)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("committing in %s/%s: %v\n%s", task, repo, err, out)
	}
}

// runsFixture builds, in a sandbox of its own, the two tasks whose runs
// Decision 28 shows, and returns the time their ages are drawn against.
// Neither has a session. W has a remove parked at trash:backend, its
// pivot. V has an add running at checkout:backend whose owner is a child
// this test started and waited for: it has exited, so the run is
// interrupted. The sandbox's wispd leaves it as it is when it starts
// again (WISP_TEST_RESUME=manual). The runs' ids and times are fixed.
func runsFixture(t *testing.T, s *sandbox) (fixNow time.Time) {
	t.Helper()
	s.Env = append(s.Env, "WISP_TEST_RESUME=manual")
	fixNow = time.Now().Truncate(time.Minute)
	fixed := func(minute int) string {
		return sqlite.Stamp(time.Date(2026, 11, 2, 10, minute, 0, 0, time.UTC))
	}
	for _, name := range []string{"W", "V"} {
		if out, err := s.Wisp(s.Path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add %s: %v\n%s", name, err, out)
		}
		s.Tmux("kill-session", "-t", "="+name+":")
	}
	// Each was last active, and last committed, a while before fixNow.
	s.SQL(`UPDATE worktree SET created_at = ?`, sqlite.Stamp(fixedCreated))
	for name, d := range map[string]time.Duration{"W": 2 * time.Hour, "V": 3 * time.Hour} {
		s.SQL(`UPDATE worktree SET last_activity_at = ? WHERE name = ?`, sqlite.Stamp(fixNow.Add(-d)), name)
		commitIn(t, s, name, "backend", fixNow.Add(-d))
	}

	exited := exec.Command("true")
	if err := exited.Run(); err != nil {
		t.Fatal(err)
	}
	type step struct {
		name, kind, state string
	}
	addRun := func(n int, task, workflow, state string, pivot, parkedSeq int, reason string, ownerPID int, steps []step) {
		t.Helper()
		id := fmt.Sprintf("qid::run:01937000-0000-7000-8000-0000000000b%d", n)
		owner, ownerStarted := any(nil), any(nil)
		if ownerPID != 0 {
			owner, ownerStarted = ownerPID, "Mon Nov  2 10:00:00 2026"
		}
		s.SQL(`INSERT INTO workflow_run (id, display_id, workflow, version, task_id, task, caller, state, pivot, reason, parked_seq,
				owner_pid, owner_started, epoch, started_at, updated_at)
			VALUES (?, ?, ?, 1, (SELECT id FROM task WHERE name = ?), ?, '{"kind":"user"}', ?, NULLIF(?, 0), NULLIF(?, ''), NULLIF(?, 0),
				?, ?, 1, ?, ?)`,
			id, qid.Qid(id).DisplayID(), workflow, task, task, state, pivot, reason, parkedSeq, owner, ownerStarted, fixed(0), fixed(n))
		for i, a := range steps {
			attempts := 1
			if a.state == "pending" {
				attempts = 0
			}
			s.SQL(`INSERT INTO workflow_activity (run_id, seq, name, kind, state, attempts) VALUES (?, ?, ?, ?, ?, ?)`,
				id, i+1, a.name, a.kind, a.state, attempts)
		}
	}
	addRun(1, "W", "remove", "parked", 3, 3, "conflict: W/backend has changes you haven't committed", 0, []step{
		{"teardown:backend", "unchecked", "done"}, {"stop", "checked", "done"}, {"trash:backend", "checked", "started"},
		{"forget:backend", "checked", "pending"}, {"logs:backend", "checked", "pending"}, {"records:backend", "local", "pending"},
	})
	addRun(2, "V", "add", "running", 0, 0, "", exited.Process.Pid, []step{
		{"records", "local", "done"}, {"checkout:backend", "checked", "started"}, {"windows", "checked", "pending"},
	})
	return fixNow
}

// runsCases are Decision 28's list and info cases, after readCases.
var runsCases = []exitCase{
	{name: "runs: list", args: []string{"list"}},
	{name: "runs: info W", args: []string{"info", "W"}},
	{name: "runs: info V", args: []string{"info", "V"}},
}

// readCases are the list and info cases, in the file's order.
var readCases = []exitCase{
	{name: "list", args: []string{"list"}},
	{name: "list --all", args: []string{"list", "--all"}},
	{name: "list --json", args: []string{"list", "--json"}},
	{name: "list --all --json", args: []string{"list", "--all", "--json"}},
	{name: "info P", args: []string{"info", "P"}},
	{name: "info Q", args: []string{"info", "Q"}},
	{name: "info S", args: []string{"info", "S"}},
	{name: "info R", args: []string{"info", "R"}},
	{name: "info D", args: []string{"info", "D"}},
	{name: "info M", args: []string{"info", "M"}},
	{name: "info A", args: []string{"info", "A"}},
	{name: "info G", args: []string{"info", "G"}},
	{name: "info I", args: []string{"info", "I"}},
	{name: "info backend/old", args: []string{"info", "backend/old"}},
	{name: "info P/backend", args: []string{"info", "P/backend"}},
	{name: "info P/frontend", args: []string{"info", "P/frontend"}},
}

// pickerFrames draws the picker as RunPick builds it, in this process
// against the sandbox's wispd and tmux server: its first frame, the frame
// after . shows every task, then a frame with each row selected in turn.
// Each frame's case is named "<label>: …". The sandbox's wispd is started
// again with its clock at fixNow (WISP_TEST_NOW), so the items it
// assembles are the ones drawn at fixNow.
func pickerFrames(t *testing.T, s *sandbox, fixNow time.Time, label string) []string {
	t.Helper()
	t.Setenv("WISP_TMUX_SOCKET", s.Sock)
	t.Setenv("HOME", s.Home)
	t.Setenv("XDG_STATE_HOME", s.Path("state"))
	// The frames are text: no colour, whatever the terminal.
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })

	// No age may come from created_at, which is fixed: it would grow by a
	// day each day. An Item's since comes from it only when it has no
	// agent, and none of its worktrees has activity or a commit. The test
	// reads the store itself to check; the picker doesn't.
	st, err := sqlite.OpenCurrent(s.Path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := view.New(st, tasksDirOf(t, s)).Gather(context.Background())
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	items := view.Assemble(f, fixNow)
	for _, it := range items {
		known := len(it.Agents) > 0
		for _, r := range it.Repos {
			id := worktree.ID(r.ID)
			known = known || !f.Worktrees[id].LastActivity.IsZero() || !f.LastCommit[id].IsZero()
		}
		if len(it.Repos) > 0 && !known {
			t.Fatalf("%s's age comes from its created_at", it.Name)
		}
	}

	s.RestartWispd("WISP_TEST_NOW=" + fixNow.Format(time.RFC3339))
	r, err := defaultReach()
	if err != nil {
		t.Fatal(err)
	}
	c, err := r.ensure(context.Background(), "picker")
	if err != nil {
		t.Fatal(err)
	}
	m := pickerWithFirstList(t, c, r.paths, func() time.Time { return fixNow })
	m.Update(tea.WindowSizeMsg{Width: pickerWidth, Height: pickerHeight})
	var frames []string
	// A frame is a case whose command names the keys pressed so far, and
	// whose stdout is what the picker shows. Frames reuse the exits format,
	// so each prints exit 0: no process exits, and the 0 only fills it.
	frame := func(name, keys string) {
		command := fmt.Sprintf("$ wisp pick   [%d×%d, keys: %s]", pickerWidth, pickerHeight, keys)
		frames = append(frames, s.caseText(label+": "+name, command, 0, m.View(), ""))
	}
	frame("first frame", "none")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(".")})
	frame("show all, "+m.Selected().Name+" selected", ".")
	// Each down moves to the next row, until the last; a picker that
	// wrapped would go on forever.
	for downs := 1; ; downs++ {
		if downs > len(items) {
			t.Fatalf("the selection still moves after %d downs, with %d tasks", downs-1, len(items))
		}
		was := m.Selected()
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
		if m.Selected() == was {
			break
		}
		frame(m.Selected().Name+" selected", fmt.Sprintf(". down×%d", downs))
	}
	return frames
}

// doneAtToken replaces the date info prints for Q's done mark, which is
// relative to fixNow so the picker's age of it stays put.
func doneAtToken(text string, fixNow time.Time) string {
	date := fixNow.Add(-3 * time.Hour).UTC().Format("Jan 2 15:04")
	return strings.ReplaceAll(text, "(marked "+date+")", "(marked $DONE_AT)")
}

// tasksDirOf is the tasks folder the sandbox's config.toml names.
func tasksDirOf(t *testing.T, s *sandbox) string {
	t.Helper()
	var c struct {
		TasksDir string `toml:"tasks_dir"`
	}
	if _, err := toml.DecodeFile(s.Path(".config/wisp/config.toml"), &c); err != nil {
		t.Fatal(err)
	}
	return c.TasksDir
}

func TestReadsMatchTheGoldenFile(t *testing.T) {
	s := readSandbox(t)
	fixNow := readsFixture(t, s)
	// Every case through wispd: the commands never open the store.
	s.CLIEnv = []string{"WISP_FORBID_STORE=1"}
	var got []string
	for _, c := range readCases {
		got = append(got, doneAtToken(s.runExitCase(c), fixNow))
	}

	second := readSandbox(t)
	runsFixture(t, second)
	second.CLIEnv = []string{"WISP_FORBID_STORE=1"}
	for _, c := range runsCases {
		got = append(got, second.runExitCase(c))
	}
	matchGolden(t, readsGolden, *updateReads, got)
}

func TestPickerMatchesTheGoldenFile(t *testing.T) {
	s := readSandbox(t)
	fixNow := readsFixture(t, s)
	got := pickerFrames(t, s, fixNow, "picker")

	second := readSandbox(t)
	secondNow := runsFixture(t, second)
	got = append(got, pickerFrames(t, second, secondNow, "runs: picker")...)
	matchGolden(t, pickerGolden, *updatePicker, got)
}

// matchGolden compares the cases got with the golden file's, or, with
// update, writes the file from them.
func matchGolden(t *testing.T, golden string, update bool, got []string) {
	t.Helper()
	if update {
		// Refuse to overwrite: a Decision's commit removes the file and
		// writes it again, so a stray -update-* can't change it.
		if _, err := os.Stat(golden); err == nil {
			t.Fatalf("%s exists: remove it first, and only in a Decision's commit; any other diff is a bug in the change", golden)
		}
		if err := os.WriteFile(golden, []byte(strings.Join(got, "")), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	data, err := os.ReadFile(golden)
	if errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s: no such file", golden)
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
				i+1, golden, len(want), len(got), unifiedDiff(golden, w, g))
		}
	}
}

// workflow list and show print the runs fixture's V, whose owner has
// exited, as wispd sends it: interrupted, at checkout:backend, never
// reading the store.
func TestWorkflowReadsShowAnInterruptedRunAsWispdSendsIt(t *testing.T) {
	s := readSandbox(t)
	runsFixture(t, s)
	s.CLIEnv = []string{"WISP_FORBID_STORE=1"}

	out, stderr, code := s.WispSplit("workflow show", s.Home, nil, "", "workflow", "show", "aaaaaafs")
	if code != 0 || !strings.Contains(out, "state     interrupted\n") || !strings.Contains(out, "at        checkout:backend\n") {
		t.Errorf("workflow show aaaaaafs exited %d, want V interrupted at checkout:backend:\n%s%s", code, out, stderr)
	}
	out, stderr, code = s.WispSplit("workflow list", s.Home, nil, "", "workflow", "list")
	if code != 0 || !regexp.MustCompile(`(?m)^aaaaaafs +add +V +interrupted +checkout:backend `).MatchString(out) {
		t.Errorf("workflow list exited %d, want V's row interrupted at checkout:backend:\n%s%s", code, out, stderr)
	}
}

var updateListJSON = flag.Bool("update-list-json", false, "write testdata/list-json.golden, once, from stage 6's build")

const listJSONGolden = "testdata/list-json.golden"

// wisp list --json is for scripts: through wispd it prints the reads
// fixture byte for byte as stage 6's wisp did, reading the store itself.
func TestListJSONIsUnchanged(t *testing.T) {
	s := readSandbox(t)
	readsFixture(t, s)
	stdout, stderr, code := s.WispSplit("list --json", s.Home, []string{"WISP_FORBID_STORE=1"}, "", "list", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("wisp list --json exited %d:\n%s", code, stderr)
	}
	got := s.normalise(stdout)
	if *updateListJSON {
		if _, err := os.Stat(listJSONGolden); err == nil {
			t.Fatalf("%s exists: it holds stage 6's output, which doesn't change", listJSONGolden)
		}
		if err := os.WriteFile(listJSONGolden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(listJSONGolden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("wisp list --json differs from stage 6's:\n%s", unifiedDiff(listJSONGolden, string(want), got))
	}
}
