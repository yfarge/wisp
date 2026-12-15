package command

import (
	"os"
	"strings"
	"sync"
	"testing"

	"wisp/lib/testkit"
)

// Two clients racing for one task through wispd: two wisp add feat-x at
// once make one task, and the loser fails and undoes nothing the winner
// made. It fails with today's name conflict when the winner's run has
// ended, and as before wispd, with feat-x busy, when it meets that run
// still holding the name. Then a wisp remove feat-x
// while wisp archive feat-x runs, paused at snapshot (its first activity
// that can pause: archive is local), is told the task is busy, and the
// archive completes.
func TestTwoClientsRacingOneTaskThroughWispd(t *testing.T) {
	s := newSandbox(t, "")
	src := s.Repo("backend")
	// The database is made first: two wisps making it at once is another race.
	if out, err := s.Wisp(s.Home, "list"); err != nil {
		t.Fatalf("wisp list: %v\n%s", err, out)
	}

	type result struct {
		stderr string
		code   int
	}
	results := make([]result, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, stderr, code := s.WispSplit("add feat-x", src, nil, "", "add", "feat-x", "--no-attach")
			results[i] = result{stderr, code}
		}()
	}
	wg.Wait()
	won := 0
	for _, r := range results {
		switch {
		case r.code == 0:
			won++
		case r.code != 1:
			t.Errorf("the loser exited %d, want 1:\n%s", r.code, r.stderr)
		case r.stderr != "wisp: worktree 'backend/feat-x' already exists\n" && !strings.HasPrefix(r.stderr, "wisp: feat-x is busy: add run "):
			t.Errorf("the loser said:\n%s\nwant the name conflict, or that feat-x is busy", r.stderr)
		}
	}
	if won != 1 {
		t.Fatalf("%d adds completed, want one: %+v", won, results)
	}
	wt := s.Path("worktrees/feat-x/backend")
	if !s.HasRecord(wt) || !testkit.Exists(wt) {
		t.Fatalf("the winner's worktree or record is gone: %v", s.listAll())
	}
	if n := s.countWhere("task", "feat-x"); n != "1" {
		t.Errorf("%s tasks feat-x, want 1", n)
	}
	if !s.HasSession("feat-x") {
		t.Error("the winner's session isn't running")
	}

	archive := s.start([]string{"WISP_FAIL_ACTIVITY=archive/snapshot=pause"}, "archive", "feat-x")
	pause := s.waitForPause()
	_, stderr, code := s.WispSplit("remove feat-x", s.Home, nil, "", "remove", "feat-x", "--force")
	if code != 1 || !strings.HasPrefix(stderr, "wisp: feat-x is busy: archive run ") {
		t.Errorf("wisp remove during the archive exited %d, said:\n%s\nwant exit 1: feat-x is busy with the archive", code, stderr)
	}
	os.Remove(pause)
	if out, code := archive.wait(); code != 0 {
		t.Fatalf("wisp archive exited %d:\n%s", code, out)
	}
	s.archivedWhole("feat-x", true)
	if !s.HasRecord(wt) {
		t.Error("the remove took feat-x's backend")
	}
	if got := s.query("SELECT group_concat(workflow || ' ' || state) FROM workflow_run WHERE task = 'feat-x' AND workflow != 'add'"); got != "archive completed" {
		t.Errorf("feat-x's other runs are %q, want its archive alone, completed", got)
	}
}
