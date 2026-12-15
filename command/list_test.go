package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
	"wisp/log"
)

// The table's "worktree gone" is the Item's Gone, which Assemble works
// out: list doesn't work it out again from the repos.
func TestListSaysGoneWhenTheItemIs(t *testing.T) {
	var out bytes.Buffer
	printTable(&out, listRows([]wire.Task{{Name: "g", Gone: true, Repos: []wire.TaskRepo{{Repo: "r", Path: "/w/r"}}}}, false))
	if !strings.Contains(out.String(), "worktree gone") {
		t.Errorf("the table doesn't say the worktree is gone:\n%s", out.String())
	}
}

func TestListMarksStateAndHidesArchived(t *testing.T) {
	r := []wire.TaskRepo{{Repo: "r", Path: "/w/r"}}
	items := []wire.Task{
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
	r := []wire.TaskRepo{{Repo: "backend", Path: "/w/backend"}}
	items := []wire.Task{
		{Name: "W", Repos: r, Run: wire.TaskRun{Workflow: "remove", State: "parked", Activity: "trash:backend"}},
		{Name: "V", Repos: r, Live: true, Run: wire.TaskRun{Workflow: "add", State: "interrupted", Activity: "checkout:backend"}},
		{Name: "O", Repos: r, OldLayout: true, Run: wire.TaskRun{Workflow: "migrate", State: "running", Activity: "move:backend"}},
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
	items := []wire.Task{
		{Name: "b", Folder: "/t/b", Repos: []wire.TaskRepo{{Repo: "r", Path: "/t/b/r"}}},
		{Name: "empty", Folder: "/t/empty"},
		{Name: "a", Repos: []wire.TaskRepo{{Repo: "r", Path: "/w/a/r"}, {Repo: "s", Path: "/w/a/s"}}, OldLayout: true},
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
	items := []wire.Task{
		{Name: "half", Folder: "/t/half", Run: wire.TaskRun{Workflow: "add", State: "interrupted", Activity: "checkout:backend"}},
		{Name: "gone", Run: wire.TaskRun{Workflow: "remove", State: "parked", Activity: "forget"}},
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

func TestListShowsTheFirstAgentsTitleWhenThereIsNoOutcome(t *testing.T) {
	r := []wire.TaskRepo{{Repo: "r", Path: "/w/r"}}
	var out bytes.Buffer
	printTable(&out, listRows([]wire.Task{
		{Name: "titled", Repos: r, Line: "Fix the flaky login test", LineIsTitle: true},
		{Name: "outcome", Repos: r, Outcome: "Ship it", Line: "Ship it"},
	}, false))
	got := out.String()
	if !strings.Contains(got, "(Fix the flaky login test)") || !strings.Contains(got, "Ship it") || strings.Contains(got, "(Ship it)") {
		t.Errorf("table:\n%s", got)
	}
}

func TestListJSONKeepsOnlyTheStoredOutcome(t *testing.T) {
	rows := listRows([]wire.Task{{Name: "x", Repos: []wire.TaskRepo{{Repo: "r", Path: "/w/r"}}, Line: "from an agent", LineIsTitle: true}}, false)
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

// tmux failing reads as nothing running in list and info. wispd, which
// asks tmux, logs why, once; the commands say nothing of it, with -v or
// without. The picker's half is the picker's
// TestThePickerWritesNothingOnStderrWhenWispdsTmuxFails.
func TestListAndInfoSayNothingOfAFailedTmuxWhichWispdLogsOnce(t *testing.T) {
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
	addtest.Worktree(t, st, "backend", "a")
	st.Close()
	t.Cleanup(func() { log.Init(false) })

	for _, verbose := range []bool{true, false} {
		for name, run := range map[string]func() error{
			"list": func() error { return RunList(nil) },
			"info": func() error { return RunInfo([]string{"a"}) },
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
	printTable(&b, listRows([]wire.Task{{Name: "ENG-1", Repos: []wire.TaskRepo{{Repo: "backend", Path: "/w/backend"}}}}, false))
	printTable(&b, nil)
	if strings.Contains(strings.ToLower(b.String()), "workspace") {
		t.Errorf("wisp list says workspace:\n%s", b.String())
	}
}

// writeConfig replaces config.toml in home with text.
func writeConfig(t *testing.T, home, text string) string {
	t.Helper()
	path := filepath.Join(home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A config.toml that no longer decodes fails list as it always has: an
// internal error (exit 1) saying "failed to load config: " and the
// decoder's own error, which main prints after "wisp: ", and nothing on
// stdout. The file breaks after wispd answers: wispd won't start on it.
func TestListSaysABrokenConfigAsBefore(t *testing.T) {
	w := isolatedWispd(t)
	writeConfig(t, w.home, "tasks_dir = [\n")
	var runErr error
	var out string
	errOut := stderrOf(t, func() { out = stdoutOf(t, func() { runErr = RunList(nil) }) })
	want := `failed to load config: toml: line 1 (last key "tasks_dir"): unexpected EOF; expected value`
	var coded *errs.Error
	if !errors.As(runErr, &coded) || coded.Code != errs.Internal || coded.Quiet || coded.Plain || runErr.Error() != want {
		t.Errorf("RunList = %v, want the internal error %q", runErr, want)
	}
	if out != "" || errOut != "" {
		t.Errorf("RunList printed %q on stdout and %q on stderr, want nothing (main prints the error)", out, errOut)
	}
}

// A renamed key in config.toml is said once, on stderr, before the list.
func TestListWarnsAboutARenamedKeyOnce(t *testing.T) {
	w := isolatedWispd(t, "[hooks]\nafter-workspace-rename = [\"x\"]\n")
	path := filepath.Join(w.home, ".config", "wisp", "config.toml")
	var runErr error
	out := outputOf(t, func() { runErr = RunList(nil) })
	if runErr != nil {
		t.Fatal(runErr)
	}
	want := "wisp: config: after-workspace-rename is now after-worktree-rename; rename it in " + path + "\n" +
		"No tasks found.\n"
	if out != want {
		t.Errorf("list wrote\n%s\nwant\n%s", out, want)
	}
}

// With wispd not answering, list says only that: config.toml's warnings
// don't print, as list reaches wispd before it reads the config
// (Decision 20).
func TestListWithWispdDownSaysOnlyThat(t *testing.T) {
	f := newDaemonFixture(t, nil) // no wispd on the socket
	writeConfig(t, f.home, "bogus = 1\n")
	var runErr error
	out := outputOf(t, func() { runErr = RunList(nil) })
	if want := "wispd isn't answering ("; runErr == nil || !strings.HasPrefix(runErr.Error(), want) || errs.CodeOf(runErr) != errs.Internal {
		t.Errorf("RunList = %v, want an internal error starting %q", runErr, want)
	}
	if out != "" {
		t.Errorf("list wrote %q, want nothing", out)
	}
}
