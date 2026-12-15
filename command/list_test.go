package command

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/gateway/sqlite"
	"wisp/log"
)

// A worktree deleted by hand after wisp made it shows as gone in wisp
// list, wisp info and the picker, which doesn't offer to start it.
func TestAWorktreeDeletedByHandShowsAsGone(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.Sock)
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "gone", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if out, err := s.Wisp(s.Home, "archive", "gone"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	if err := os.RemoveAll(s.Path("worktrees/gone/backend")); err != nil {
		t.Fatal(err)
	}

	if out, _ := s.Wisp(s.Home, "list", "--all"); !strings.Contains(out, "worktree gone") {
		t.Errorf("wisp list --all doesn't say the worktree is gone:\n%s", out)
	}
	if out, _ := s.Wisp(s.Home, "info", "gone"); !strings.Contains(out, "worktree missing") {
		t.Errorf("wisp info doesn't say the worktree is missing:\n%s", out)
	}
	if out, _ := s.Wisp(s.Home, "list", "--all", "--json"); !strings.Contains(out, `"missing": true`) {
		t.Errorf("wisp list --all --json doesn't say the worktree is missing:\n%s", out)
	}

	p := client.PathsIn(s.Path("state/wisp"))
	m := pickerWithFirstList(t, client.New(p.Socket, client.WithKind("picker")), p, time.Now)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(".")}) // it's archived
	if it := m.Selected(); it == nil || it.Name != "gone" {
		t.Fatalf("the picker selected %+v, want gone", it)
	}
	frame := ansi.Strip(m.View())
	for _, want := range []string{"worktree gone", "Its worktree is gone, so it can't start."} {
		if !strings.Contains(frame, want) {
			t.Errorf("the picker doesn't say %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "enter resume") {
		t.Errorf("the picker offers to resume a task whose worktree is gone:\n%s", frame)
	}
}

// The table's "worktree gone" is the Item's Gone, which Assemble works
// out: list doesn't work it out again from the repos.
func TestListSaysGoneWhenTheItemIs(t *testing.T) {
	var out bytes.Buffer
	printTable(&out, listRows([]view.Item{{Name: "g", Gone: true, Repos: []view.RepoRow{{Repo: "r", Path: "/w/r"}}}}, false))
	if !strings.Contains(out.String(), "worktree gone") {
		t.Errorf("the table doesn't say the worktree is gone:\n%s", out.String())
	}
}

func TestListMarksStateAndHidesArchived(t *testing.T) {
	r := []view.RepoRow{{Repo: "r", Path: "/w/r"}}
	items := []view.Item{
		{Name: "live", Repos: r, Live: true},
		{Name: "quiet", Repos: r},
		{Name: "old", Repos: r, Dormant: true},
		{Name: "away", Repos: r, Archived: true},
	}
	var out bytes.Buffer
	printTable(&out, listRows(items, false))
	got := out.String()
	for _, want := range []string{"live", "active", "quiet", "no session", "old", "☾ dormant"} {
		if !strings.Contains(got, want) {
			t.Errorf("table lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "away") {
		t.Errorf("an archived task shows by default:\n%s", got)
	}
	out.Reset()
	printTable(&out, listRows(items, true))
	if !strings.Contains(out.String(), "archived") {
		t.Errorf("--all hides the archived one:\n%s", out.String())
	}
}

// A task with an unfinished run names it in its state cell (Decision 28):
// its workflow and where it stands, after the task's own state. list
// --json keeps its shape.
func TestListStateNamesARun(t *testing.T) {
	r := []view.RepoRow{{Repo: "backend", Path: "/w/backend"}}
	items := []view.Item{
		{Name: "W", Repos: r, Run: view.RunRow{Workflow: "remove", State: "parked", Activity: "trash:backend"}},
		{Name: "V", Repos: r, Live: true, Run: view.RunRow{Workflow: "add", State: "interrupted", Activity: "checkout:backend"}},
		{Name: "O", Repos: r, OldLayout: true, Run: view.RunRow{Workflow: "migrate", State: "running", Activity: "move:backend"}},
		{Name: "Q", Repos: r},
	}
	var out bytes.Buffer
	printTable(&out, listRows(items, false))
	for name, want := range map[string]string{
		"W": "no session, remove parked", "V": "active, add interrupted",
		"O": "no session, old layout, migrate running", "Q": "no session",
	} {
		var row string
		for _, line := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(line, name+" ") {
				row = line
			}
		}
		if !strings.Contains(row, "  "+want+"  ") {
			t.Errorf("%s's row: %q, want the state %q", name, row, want)
		}
	}

	data, err := json.Marshal(listRows(items, false))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "remove") || strings.Contains(string(data), "parked") {
		t.Errorf("list --json names the run: %s", data)
	}
}

// The rows are sorted by name, skip tasks with no worktree, and take the
// folder from the first repo's path when the task has none.
func TestListSkipsTasksWithNoWorktree(t *testing.T) {
	items := []view.Item{
		{Name: "b", Folder: "/t/b", Repos: []view.RepoRow{{Repo: "r", Path: "/t/b/r"}}},
		{Name: "empty", Folder: "/t/empty"},
		{Name: "a", Repos: []view.RepoRow{{Repo: "r", Path: "/w/a/r"}, {Repo: "s", Path: "/w/a/s"}}, OldLayout: true},
	}
	rows := listRows(items, true)
	if len(rows) != 2 || rows[0].Name != "a" || rows[1].Name != "b" {
		t.Fatalf("rows = %+v, want a then b", rows)
	}
	if rows[0].Folder != "/w/a/r" || rows[1].Folder != "/t/b" {
		t.Errorf("folders = %q, %q", rows[0].Folder, rows[1].Folder)
	}
	if !rows[0].old || rows[1].old {
		t.Errorf("old layout = %v, %v", rows[0].old, rows[1].old)
	}
	if len(listRows(nil, false)) != 0 || listRows(nil, false) == nil {
		t.Errorf("no items give %#v, want an empty, non-nil slice", listRows(nil, false))
	}
}

// A task with no worktree left but an unfinished run (an add cut short
// before its first checkout, a remove parked after its last trash) keeps
// its row, so wisp list shows the run waiting on it. Its folder is "-"
// when the task has none.
func TestListKeepsATaskWithNoWorktreeButARun(t *testing.T) {
	items := []view.Item{
		{Name: "half", Folder: "/t/half", Run: view.RunRow{Workflow: "add", State: "interrupted", Activity: "checkout:backend"}},
		{Name: "gone", Run: view.RunRow{Workflow: "remove", State: "parked", Activity: "forget"}},
		{Name: "empty", Folder: "/t/empty"},
	}
	rows := listRows(items, false)
	if len(rows) != 2 || rows[0].Name != "gone" || rows[1].Name != "half" {
		t.Fatalf("rows = %+v, want gone then half", rows)
	}
	var out bytes.Buffer
	printTable(&out, rows)
	for name, want := range map[string][2]string{
		"half": {"no session, add interrupted", "/t/half"},
		"gone": {"no session, remove parked", "-"},
	} {
		var row string
		for _, line := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(line, name+" ") {
				row = strings.TrimSpace(line)
			}
		}
		if !strings.Contains(row, "  "+want[0]+"  ") || !strings.HasSuffix(row, "  "+want[1]) {
			t.Errorf("%s's row: %q, want the state %q and the folder %q", name, row, want[0], want[1])
		}
	}
}

// wisp list has a row per task naming its repos; --json an object per task
// with a repos array.
func TestListShowsOneRowPerTaskWithItsRepos(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	out, err := s.Wisp(s.Home, "list")
	if err != nil || !strings.Contains(out, "feat  backend, frontend") {
		t.Errorf("wisp list: %v, want a row feat  backend, frontend\n%s", err, out)
	}

	out, err = s.Wisp(s.Home, "list", "--json")
	if err != nil {
		t.Fatalf("wisp list --json: %v\n%s", err, out)
	}
	var tasks []map[string]any
	if err := json.Unmarshal([]byte(out), &tasks); err != nil {
		t.Fatalf("wisp list --json: %v\n%s", err, out)
	}
	if len(tasks) != 1 {
		t.Fatalf("%d objects, want one, for the task\n%s", len(tasks), out)
	}
	tk := tasks[0]
	for _, k := range []string{"name", "folder", "repos", "archived", "live", "dormant"} {
		if _, ok := tk[k]; !ok {
			t.Errorf("no %q in %v", k, tk)
		}
	}
	if tk["name"] != "feat" || tk["folder"] != s.Path("worktrees/feat") || tk["live"] != true {
		t.Errorf("task: %v", tk)
	}
	repos, _ := tk["repos"].([]any)
	if len(repos) != 2 {
		t.Fatalf("repos: %v", tk["repos"])
	}
	for i, name := range []string{"backend", "frontend"} {
		r, _ := repos[i].(map[string]any)
		if r["repo"] != name || r["path"] != s.Path("worktrees/feat/"+name) || r["branch"] != "feat" || r["missing"] != false {
			t.Errorf("repo %d: %v", i, r)
		}
	}
}

func TestListShowsTheFirstAgentsTitleWhenThereIsNoOutcome(t *testing.T) {
	r := []view.RepoRow{{Repo: "r", Path: "/w/r"}}
	var out bytes.Buffer
	printTable(&out, listRows([]view.Item{
		{Name: "titled", Repos: r, Line: "Fix the flaky login test", LineIsTitle: true},
		{Name: "outcome", Repos: r, Outcome: "Ship it", Line: "Ship it"},
	}, false))
	got := out.String()
	if !strings.Contains(got, "(Fix the flaky login test)") || !strings.Contains(got, "Ship it") || strings.Contains(got, "(Ship it)") {
		t.Errorf("table:\n%s", got)
	}
}

func TestListJSONKeepsOnlyTheStoredOutcome(t *testing.T) {
	rows := listRows([]view.Item{{Name: "x", Repos: []view.RepoRow{{Repo: "r", Path: "/w/r"}}, Line: "from an agent", LineIsTitle: true}}, false)
	b, _ := json.Marshal(rows[0])
	if strings.Contains(string(b), "from an agent") || !strings.Contains(string(b), `"about":""`) {
		t.Errorf("json = %s", b)
	}
}

// A failing database fails the whole read: an internal error, and nothing
// printed (Decision 14).
func TestListFailsWhenTheDatabaseFails(t *testing.T) {
	isolatedState(t)
	st, err := sqlite.OpenCurrent(sqlite.DefaultPath()) // isolatedState's wispd made it
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("DROP TABLE port_block"); err != nil {
		t.Fatal(err)
	}
	st.Close()

	var runErr error
	out := stdoutOf(t, func() { runErr = RunList(nil) })
	const prefix = "failed to list tasks: reading task numbers: "
	if runErr == nil || errs.CodeOf(runErr) != errs.Internal || !strings.HasPrefix(runErr.Error(), prefix) {
		t.Errorf("RunList = %v, want an internal error starting %q", runErr, prefix)
	}
	if out != "" {
		t.Errorf("RunList printed %q, want nothing", out)
	}
}

// tmux failing reads as nothing running in list, info and the picker.
// wispd, which asks tmux, logs why, once; the commands say nothing of it,
// with -v or without, and the picker never writes on stderr, its screen.
func TestListAndInfoLogATmuxErrorWhenVerboseAndThePickerDoesNot(t *testing.T) {
	// wispd's tmux fails.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\necho 'tmux broke' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	w := isolatedWispd(t)
	st, err := sqlite.OpenCurrent(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	addTaskWorktree(t, st, "backend", "a")
	st.Close()
	t.Cleanup(func() { log.Init(false) })

	for _, verbose := range []bool{true, false} {
		for name, run := range map[string]func() error{
			"list": func() error { return RunList(nil) },
			"info": func() error { return RunInfo([]string{"a"}) },
			"picker": func() error {
				pickerWithFirstList(t, client.New(w.Socket, client.WithKind("picker")), w.Paths, time.Now)
				return nil
			},
		} {
			var runErr error
			stderr := stderrOf(t, func() {
				log.Init(verbose) // its handler writes to stderrOf's file
				stdoutOf(t, func() { runErr = run() })
			})
			if runErr != nil {
				t.Errorf("%s (verbose %v): %v, want no error", name, verbose, runErr)
			}
			if stderr != "" {
				t.Errorf("%s (verbose %v) wrote %q on stderr; want nothing", name, verbose, stderr)
			}
		}
	}
	if n := strings.Count(w.Log(), "tmux failed; tasks read as not running"); n != 1 {
		t.Errorf("wispd logged tmux's failure %d times, want once:\n%s", n, w.Log())
	}
}

func TestNoUserFacingTextSaysWorkspace(t *testing.T) {
	var b strings.Builder
	printTable(&b, listRows([]view.Item{{Name: "ENG-1", Repos: []view.RepoRow{{Repo: "backend", Path: "/w/backend"}}}}, false))
	printTable(&b, nil)
	if strings.Contains(strings.ToLower(b.String()), "workspace") {
		t.Errorf("wisp list says workspace:\n%s", b.String())
	}
}
