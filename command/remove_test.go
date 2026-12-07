package command

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/workspace"
)

func TestRemovesOnlyFoldersInsideTheWorktreeDir(t *testing.T) {
	cases := map[string]bool{
		"/home/me/worktrees/backend/feat": true,
		"/home/me/worktrees/backend":      true,
		"/home/me/worktrees":              false,
		"/home/me/worktrees-old/x":        false,
		"/home/me/worktrees/../code/x":    false,
		"/home/me":                        false,
		"":                                false,
	}
	for path, want := range cases {
		if got := insideDir(path, "/home/me/worktrees/"); got != want {
			t.Errorf("insideDir(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestRemoveRefusesToLoseWorkWithoutForce(t *testing.T) {
	if err := refuseRemove("backend/x", 0, 0, nil, false); err != nil {
		t.Errorf("clean: %v", err)
	}
	if err := refuseRemove("backend/x", 3, 2, nil, true); err != nil {
		t.Errorf("forced: %v", err)
	}
	err := refuseRemove("backend/x", 3, 2, nil, false)
	if err == nil || !strings.Contains(err.Error(), "3 uncommitted changes") || !strings.Contains(err.Error(), "2 commits on no remote") || !strings.Contains(err.Error(), "--force") {
		t.Errorf("dirty: %v", err)
	}
	if err := refuseRemove("backend/x", 0, 1, nil, false); err == nil || strings.Contains(err.Error(), "uncommitted") {
		t.Errorf("unpushed only: %v", err)
	}
}

func TestRemovingFromATaskNeedsTheQualifiedNameOrTask(t *testing.T) {
	m := taskMembers()[0]
	if err := taskGuard("ENG-1", m, false); err == nil || !strings.Contains(err.Error(), "backend/ENG-1") || !strings.Contains(err.Error(), "--task") {
		t.Errorf("bare name: %v", err)
	}
	if err := taskGuard("backend/ENG-1", m, false); err != nil {
		t.Errorf("qualified: %v", err)
	}
	lone := &workspace.Workspace{Name: "x", RepoName: "backend"}
	if err := taskGuard("x", lone, false); err != nil {
		t.Errorf("lone: %v", err)
	}
}

func TestRemoveRefusesWhenGitCantSayWhatWouldBeLost(t *testing.T) {
	broken := t.TempDir()
	os.WriteFile(filepath.Join(broken, ".git"), []byte("gitdir: /nowhere\n"), 0o644)
	_, _, err := gitUnsaved(broken)
	if err == nil {
		t.Fatal("gitUnsaved on a broken worktree: no error")
	}
	if err := refuseRemove("backend/x", 0, 0, err, false); err == nil || !strings.Contains(err.Error(), "couldn't check") || !strings.Contains(err.Error(), "--force") {
		t.Errorf("refuseRemove = %v", err)
	}
	if err := refuseRemove("backend/x", 0, 0, err, true); err != nil {
		t.Errorf("forced: %v", err)
	}
}
