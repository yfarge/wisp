package command

import (
	"strings"
	"testing"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-setup/ports"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
)

// wisp info says what the picker says of a setup: one that died with tmux
// isn't "running" days later, and a start time carries its date.
func TestInfoSaysWhereSetupStands(t *testing.T) {
	started := time.Date(2026, 12, 1, 10, 3, 1, 0, time.Local)
	ended := started.Add(90 * time.Second)
	cases := []struct {
		row  view.SetupRow
		want string
	}{
		{view.SetupRow{State: setupruns.NotRun.String()}, "never run by wisp"},
		{view.SetupRow{State: setupruns.Running.String(), Running: true, StartedAt: started}, "running since Dec 1 10:03:01"},
		{view.SetupRow{State: setupruns.Died.String(), Failed: true, StartedAt: started}, "ended without finishing (started Dec 1 10:03:01)"},
		{view.SetupRow{State: setupruns.Failed.String(), Failed: true, StartedAt: started, FinishedAt: ended, ExitCode: 3}, "failed (exit 3) after 1m30s, Dec 1 10:04"},
		{view.SetupRow{State: setupruns.Succeeded.String(), StartedAt: started, FinishedAt: ended}, "ok in 1m30s, Dec 1 10:04"},
		{view.SetupRow{State: setupruns.Succeeded.String(), Stale: true, StartedAt: started, FinishedAt: ended}, "ok in 1m30s, Dec 1 10:04; stale (a lockfile changed since)"},
		{view.SetupRow{State: setupruns.Running.String(), Running: true, Stale: true, StartedAt: started}, "running since Dec 1 10:03:01; stale (a lockfile changed since)"},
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
	w := addTaskWorktree(t, st, "backend", "ENG-1")

	n, err := ports.Number(st.DB, w.TaskID.Qid())
	if err != nil || n != 0 {
		t.Fatalf("ports.Number = %d, %v; want 0", n, err)
	}
	if got := numberLine(n, 0, 0); got != "none yet (given at first setup)" {
		t.Errorf("numberLine = %q", got)
	}
	if env := sessionEnv(n); env != nil {
		t.Errorf("sessionEnv = %v, want no WISP_NUMBER", env)
	}
}

// wisp info P/frontend names the worktree first and shows only its repo,
// with the task's rows and its agents. Its state row's old layout is the
// worktree's, not the task's.
func TestInfoOfOneWorktreeShowsOnlyIt(t *testing.T) {
	created := time.Date(2026, 11, 1, 10, 0, 0, 0, time.Local)
	it := view.Item{
		ID: "t1", Name: "P", Session: "P", Folder: "/w/P", Outcome: "ship it",
		Number: 3, PortFirst: 20030, PortLast: 20039, OldLayout: true, Live: true,
		Windows: []view.WindowRow{{Index: 0, Name: "backend:terminal"}, {Index: 1, Name: "frontend:terminal"}},
		Repos: []view.RepoRow{
			{ID: "w1", Repo: "backend", RepoURL: "/o/backend", Address: "P/backend", Path: "/old/backend", Branch: "P", Created: created, OldLayout: true, Setup: view.SetupRow{State: "not run"}},
			{ID: "w2", Repo: "frontend", RepoURL: "/o/frontend", Address: "P/frontend", Path: "/w/P/frontend", Branch: "P", Created: created, Setup: view.SetupRow{State: "not run"}},
		},
		Agents: []view.AgentRow{{TmuxPane: "%91", Harness: "claude", Status: "needs_you", Reason: "approval", Title: "fix the parser"}},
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

// info finds its target before Gather reads the Items. A task or a
// worktree removed in between is not found, as lookupTarget says when it
// finds none.
func TestInfoOfATargetRemovedBeforeTheGather(t *testing.T) {
	items := []view.Item{{ID: "t1", Name: "P", Repos: []view.RepoRow{{ID: "w1", Repo: "backend"}}}}
	p := &task.Task{ID: "t1", Name: "P"}
	cases := map[string]struct {
		target target
		want   string
	}{
		"the task":   {target{Task: &task.Task{ID: "t2", Name: "Q"}}, "no task called Q"},
		"a worktree": {target{Task: p, Worktree: &task.Worktree{ID: "w2", TaskID: "t1", TaskName: "P", RepoName: "frontend"}}, "P has no frontend worktree"},
	}
	for name, c := range cases {
		if _, err := infoItem(items, c.target); errs.CodeOf(err) != errs.NotFound || err == nil || err.Error() != c.want {
			t.Errorf("%s removed: %v, want not_found %q", name, err, c.want)
		}
	}

	it, err := infoItem(items, target{Task: p, Worktree: &task.Worktree{ID: "w1", TaskID: "t1", TaskName: "P", RepoName: "backend"}})
	if err != nil || it.ID != "t1" {
		t.Errorf("P/backend: %+v, %v; want P's Item", it, err)
	}
	if it, err := infoItem(items, target{Task: p}); err != nil || it.ID != "t1" {
		t.Errorf("P: %+v, %v; want P's Item", it, err)
	}
}

// wisp info has a run row for a task with an unfinished run (Decision 28):
// the workflow, where it stands, the activity it is at, why it parked,
// and the command that shows it. It sits after the task's state, and a
// task with no run has none.
func TestInfoRunRow(t *testing.T) {
	it := view.Item{ID: "t1", Name: "W", Session: "W", Folder: "/w/W", Archived: true,
		Repos: []view.RepoRow{{ID: "w1", Repo: "backend", Setup: view.SetupRow{State: "not run"}}}}
	cases := map[string]struct {
		run  view.RunRow
		want string // the rows from number to session
	}{
		"no run": {want: "number     none yet (given at first setup)\nstate      archived\nsession    W (not running)\n"},
		"parked": {
			run: view.RunRow{DisplayID: "ab12cd34", Workflow: "remove", State: "parked", Activity: "trash:backend",
				Reason: "conflict: backend has changes you haven't pushed"},
			want: "number     none yet (given at first setup)\nstate      archived\n" +
				"run        remove parked at trash:backend: conflict: backend has changes you haven't pushed; wisp workflow show ab12cd34\n" +
				"session    W (not running)\n",
		},
		"interrupted": {
			run:  view.RunRow{DisplayID: "ef56ab78", Workflow: "add", State: "interrupted", Activity: "checkout:backend"},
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
	got := runLine(view.RunRow{DisplayID: "ab12cd34", Workflow: "remove", State: "parked", Activity: "trash:backend",
		Reason: "conflict:\nbackend has\tchanges"})
	if want := "remove parked at trash:backend: conflict: backend has changes; wisp workflow show ab12cd34"; got != want {
		t.Errorf("runLine = %q, want %q", got, want)
	}
}
