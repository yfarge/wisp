package command

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// wisp info says what the picker says of a setup: one that died with tmux
// isn't "running" days later, and a start time carries its date.
func TestInfoSaysWhereSetupStands(t *testing.T) {
	started := time.Date(2026, 12, 1, 10, 3, 1, 0, time.Local)
	ended := started.Add(90 * time.Second)
	cases := []struct {
		row  wire.TaskSetup
		want string
	}{
		{wire.TaskSetup{State: wire.SetupNotRun}, "never run by wisp"},
		{wire.TaskSetup{State: wire.SetupRunning, Running: true, StartedAt: started}, "running since Dec 1 10:03:01"},
		{wire.TaskSetup{State: wire.SetupDied, Failed: true, StartedAt: started}, "ended without finishing (started Dec 1 10:03:01)"},
		{wire.TaskSetup{State: wire.SetupFailed, Failed: true, StartedAt: started, FinishedAt: ended, ExitCode: 3}, "failed (exit 3) after 1m30s, Dec 1 10:04"},
		{wire.TaskSetup{State: wire.SetupSucceeded, StartedAt: started, FinishedAt: ended}, "ok in 1m30s, Dec 1 10:04"},
		{wire.TaskSetup{State: wire.SetupSucceeded, Stale: true, StartedAt: started, FinishedAt: ended}, "ok in 1m30s, Dec 1 10:04; stale (a lockfile changed since)"},
		{wire.TaskSetup{State: wire.SetupRunning, Running: true, Stale: true, StartedAt: started}, "running since Dec 1 10:03:01; stale (a lockfile changed since)"},
	}
	for _, c := range cases {
		if got := setupLine(c.row); got != c.want {
			t.Errorf("%s (stale %v): %q, want %q", c.row.State, c.row.Stale, got, c.want)
		}
	}
}

func TestNumberLineShowsThePortBlock(t *testing.T) {
	cases := []struct {
		n, first, last int
		want           string
	}{
		{0, 0, 0, "none yet (given at first setup)"},
		{1, 20010, 20019, "1, ports 20010–20019"},
		{4, 20040, 20049, "4, ports 20040–20049"},
	}
	for _, c := range cases {
		if got := numberLine(c.n, c.first, c.last); got != c.want {
			t.Errorf("numberLine(%d, %d, %d) = %q, want %q", c.n, c.first, c.last, got, c.want)
		}
	}
}

// A task whose setup never ran has no number: ports says 0, info says so
// and its sessions get no WISP_NUMBER.
func TestATaskWhoseSetupNeverRanHasNoNumber(t *testing.T) {
	st := openTestStore(t)
	w := addtest.Worktree(t, st, "backend", "ENG-1")

	n, err := ports.Number(st.DB, w.TaskID.Qid())
	if err != nil || n != 0 {
		t.Fatalf("ports.Number = %d, %v; want 0", n, err)
	}
	if got := numberLine(n, 0, 0); got != "none yet (given at first setup)" {
		t.Errorf("numberLine = %q", got)
	}
	if env := resume.SessionEnv(n); env != nil {
		t.Errorf("sessionEnv = %v, want no WISP_NUMBER", env)
	}
}

// wisp info P/frontend names the worktree first and shows only its repo,
// with the task's rows and its agents. Its state row's old layout is the
// worktree's, not the task's.
func TestInfoOfOneWorktreeShowsOnlyIt(t *testing.T) {
	created := time.Date(2026, 11, 1, 10, 0, 0, 0, time.Local)
	it := wire.Task{
		ID: "t1", Name: "P", Session: "P", Folder: "/w/P", Outcome: "ship it",
		Number: 3, PortFirst: 20030, PortLast: 20039, OldLayout: true, Live: true,
		Windows: []wire.TaskWindow{{Index: 0, Name: "backend:terminal"}, {Index: 1, Name: "frontend:terminal"}},
		Repos: []wire.TaskRepo{
			{ID: "w1", Repo: "backend", RepoURL: "/o/backend", Address: "P/backend", Path: "/old/backend", Branch: "P", Created: created, OldLayout: true, Setup: wire.TaskSetup{State: "not run"}},
			{ID: "w2", Repo: "frontend", RepoURL: "/o/frontend", Address: "P/frontend", Path: "/w/P/frontend", Branch: "P", Created: created, Setup: wire.TaskSetup{State: "not run"}},
		},
		Agents: []wire.TaskAgent{{TmuxPane: "%91", Harness: "claude", Status: "needs_you", Reason: "approval", Glyph: "!", Said: "needs you (approval)", Title: "fix the parser"}},
	}
	var b strings.Builder
	printInfo(&b, it, "w2")
	want := `worktree   P/frontend
task       P
about      ship it
folder     /w/P
number     3, ports 20030–20039
session    P (running)
windows    0:backend:terminal  1:frontend:terminal

repo       frontend (/o/frontend)
path       /w/P/frontend
branch     P
created    Nov 1 2026 10:00
setup      never run by wisp

agent      claude needs you (approval) in %91: fix the parser
`
	if b.String() != want {
		t.Errorf("printInfo of P/frontend:\n%s\nwant:\n%s", b.String(), want)
	}

	b.Reset()
	printInfo(&b, it, "w1")
	if out := b.String(); !hasRow(out, "worktree", "P/backend") || !hasRow(out, "state", "old layout (wisp migrate moves it)") ||
		!hasRow(out, "repo", "backend (/o/backend)") || hasRow(out, "repo", "frontend (/o/frontend)") {
		t.Errorf("printInfo of P/backend:\n%s\nwant its worktree row, the old layout and only its repo", out)
	}
}

// wisp info has a run row for a task with an unfinished run (Decision 28):
// the workflow, where it stands, the activity it is at, why it parked,
// and the command that shows it. It sits after the task's state, and a
// task with no run has none.
func TestInfoRunRow(t *testing.T) {
	it := wire.Task{ID: "t1", Name: "W", Session: "W", Folder: "/w/W", Archived: true,
		Repos: []wire.TaskRepo{{ID: "w1", Repo: "backend", Setup: wire.TaskSetup{State: "not run"}}}}
	cases := map[string]struct {
		run  wire.TaskRun
		want string // the rows from number to session
	}{
		"no run": {want: "number     none yet (given at first setup)\nstate      archived\nsession    W (not running)\n"},
		"parked": {
			run: wire.TaskRun{DisplayID: "ab12cd34", Workflow: "remove", State: "parked", Activity: "trash:backend",
				Reason: "conflict: backend has changes you haven't pushed"},
			want: "number     none yet (given at first setup)\nstate      archived\n" +
				"run        remove parked at trash:backend: conflict: backend has changes you haven't pushed; wisp workflow show ab12cd34\n" +
				"session    W (not running)\n",
		},
		"interrupted": {
			run:  wire.TaskRun{DisplayID: "ef56ab78", Workflow: "add", State: "interrupted", Activity: "checkout:backend"},
			want: "number     none yet (given at first setup)\nstate      archived\nrun        add interrupted at checkout:backend; wisp workflow show ef56ab78\nsession    W (not running)\n",
		},
	}
	for name, c := range cases {
		it.Run = c.run
		var b strings.Builder
		printInfo(&b, it, "")
		out := b.String()
		start, end := strings.Index(out, "number"), strings.Index(out, "\n\n")
		if start < 0 || end < 0 || out[start:end+1] != c.want {
			t.Errorf("%s: printInfo:\n%s\nwant these rows:\n%s", name, out, c.want)
		}
	}
}

// info's run row keeps to one line: a reason's line breaks are spaces.
func TestRunLineIsOneLine(t *testing.T) {
	got := runLine(wire.TaskRun{DisplayID: "ab12cd34", Workflow: "remove", State: "parked", Activity: "trash:backend",
		Reason: "conflict:\nbackend has\tchanges"})
	if want := "remove parked at trash:backend: conflict: backend has changes; wisp workflow show ab12cd34"; got != want {
		t.Errorf("runLine = %q, want %q", got, want)
	}
}

// openTestStore opens an empty database that closes with the test.
func openTestStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}
