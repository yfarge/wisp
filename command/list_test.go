package command

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"wisp/pick"
	"wisp/store"
)

// A worktree deleted by hand after wisp made it shows as gone in wisp
// list, wisp info and the picker, which doesn't offer to start it.
func TestAWorktreeDeletedByHandShowsAsGone(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "gone", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.home, "archive", "backend/gone"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	if err := os.RemoveAll(s.path("worktrees/backend/gone")); err != nil {
		t.Fatal(err)
	}

	if out, _ := s.wisp(s.home, "list", "--all"); !strings.Contains(out, "worktree gone") {
		t.Errorf("wisp list --all doesn't say the worktree is gone:\n%s", out)
	}
	if out, _ := s.wisp(s.home, "info", "backend/gone"); !strings.Contains(out, "worktree missing") {
		t.Errorf("wisp info doesn't say the worktree is missing:\n%s", out)
	}
	st, err := store.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	items, err := pick.Load(st)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || !items[0].Repos[0].Gone {
		t.Errorf("the picker's item doesn't know its worktree is gone: %+v", items[0].Repos)
	}
}

func TestListMarksStateAndHidesArchived(t *testing.T) {
	entries := []listEntry{
		{Name: "live", Repo: "r", Branch: "live", TmuxActive: true},
		{Name: "quiet", Repo: "r", Branch: "quiet"},
		{Name: "old", Repo: "r", Branch: "old", Dormant: true},
		{Name: "away", Repo: "r", Branch: "away", Archived: true},
	}
	var out bytes.Buffer
	printTable(&out, visible(entries, false))
	got := out.String()
	for _, want := range []string{"live", "active", "quiet", "no session", "old", "☾ dormant"} {
		if !strings.Contains(got, want) {
			t.Errorf("table lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "away") {
		t.Errorf("an archived workspace shows by default:\n%s", got)
	}
	out.Reset()
	printTable(&out, visible(entries, true))
	if !strings.Contains(out.String(), "archived") {
		t.Errorf("--all hides the archived one:\n%s", out.String())
	}
}
