package worktree

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var trashNow = time.Date(2026, 12, 7, 15, 4, 5, 0, time.Local)

func TestTrashMovesTheWorktreeAndGitForgetsIt(t *testing.T) {
	_, clone, _ := remoteRepos(t)
	dir := t.TempDir()
	wt := filepath.Join(dir, "wt")
	gitIn(t, clone, "worktree", "add", "-q", "-b", "feat", wt)
	os.WriteFile(filepath.Join(wt, "file.txt"), []byte("x"), 0o644)
	trash := filepath.Join(dir, ".trash")

	got, err := Trash(wt, trash, "backend-feat", trashNow)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(trash, "backend-feat-20261207-150405"); got != want {
		t.Errorf("moved to %s, want %s", got, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("%s is still there: %v", wt, err)
	}
	if _, err := os.Stat(filepath.Join(got, "file.txt")); err != nil {
		t.Errorf("the files didn't move: %v", err)
	}
	if list := gitIn(t, clone, "worktree", "list", "--porcelain"); strings.Contains(list, wt) {
		t.Errorf("git still lists %s:\n%s", wt, list)
	}
	gitIn(t, clone, "branch", "-D", "feat") // git no longer thinks it's checked out
}

func TestTrashGivesTheSameNameInOneSecondItsOwnEntry(t *testing.T) {
	dir := t.TempDir()
	trash := filepath.Join(dir, ".trash")
	var got []string
	for _, n := range []string{"a", "b"} {
		p := filepath.Join(dir, n)
		os.MkdirAll(p, 0o755)
		os.WriteFile(filepath.Join(p, n+".txt"), []byte(n), 0o644)
		moved, err := Trash(p, trash, "backend-x", trashNow)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, moved)
	}
	if got[0] == got[1] {
		t.Fatalf("both moved to %s", got[0])
	}
	for i, n := range []string{"a", "b"} {
		if _, err := os.Stat(filepath.Join(got[i], n+".txt")); err != nil {
			t.Errorf("%s: %v", got[i], err)
		}
	}
}

func TestTrashMovesAPlainFolder(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "plain")
	os.MkdirAll(p, 0o755)
	got, err := Trash(p, filepath.Join(dir, ".trash"), "backend-plain", trashNow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(got); err != nil {
		t.Error(err)
	}
}

func TestTrashLeavesAnAdminFolderThatPointsElsewhere(t *testing.T) {
	dir := t.TempDir()
	wt, admin := filepath.Join(dir, "wt"), filepath.Join(dir, "repo", ".git", "worktrees", "wt")
	os.MkdirAll(wt, 0o755)
	os.MkdirAll(admin, 0o755)
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+admin+"\n"), 0o644)
	os.WriteFile(filepath.Join(admin, "gitdir"), []byte(filepath.Join(dir, "other", ".git")+"\n"), 0o644)

	if _, err := Trash(wt, filepath.Join(dir, ".trash"), "backend-wt", trashNow); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(admin); err != nil {
		t.Errorf("deleted an admin folder that belongs to another worktree: %v", err)
	}
}
