package worktree

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

var trashNow = time.Date(2026, 12, 7, 15, 4, 5, 0, time.Local)

func TestTrashMovesTheWorktreeAndGitForgetsIt(t *testing.T) {
	_, clone, _ := remoteRepos(t)
	dir := t.TempDir()
	wt := filepath.Join(dir, "wt")
	gitIn(t, clone, "worktree", "add", "-q", "-b", "feat", wt)
	if err := os.WriteFile(filepath.Join(wt, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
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
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, n+".txt"), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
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
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := Trash(p, filepath.Join(dir, ".trash"), "backend-plain", trashNow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(got); err != nil {
		t.Error(err)
	}
}

func TestTrashRefusesAWorktreeWhoseAdminFolderPointsElsewhere(t *testing.T) {
	dir := t.TempDir()
	wt, admin := filepath.Join(dir, "wt"), filepath.Join(dir, "repo", ".git", "worktrees", "wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(admin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+admin+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(admin, "gitdir"), []byte(filepath.Join(dir, "other", ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := Trash(wt, filepath.Join(dir, ".trash"), "backend-wt", trashNow); err == nil {
		t.Error("trashed a worktree git would still have registered")
	}
	if _, err := os.Stat(admin); err != nil {
		t.Errorf("deleted an admin folder that belongs to another worktree: %v", err)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("moved the worktree anyway: %v", err)
	}
}

// A worktree whose admin folder is gone (deleted by hand, or git pruned
// it) is one git no longer knows: Trash moves it like a plain folder.
func TestTrashMovesAWorktreeGitHasForgotten(t *testing.T) {
	_, clone, _ := remoteRepos(t)
	dir := t.TempDir()
	wt := filepath.Join(dir, "wt")
	gitIn(t, clone, "worktree", "add", "-q", "-b", "feat", wt)
	if err := os.RemoveAll(filepath.Join(clone, ".git", "worktrees", "wt")); err != nil {
		t.Fatal(err)
	}

	got, err := Trash(wt, filepath.Join(dir, ".trash"), "backend-feat", trashNow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("%s is still there: %v", wt, err)
	}
	if _, err := os.Stat(filepath.Join(got, ".git")); err != nil {
		t.Errorf("the folder didn't move: %v", err)
	}
}

func TestTrashForgetsAWorktreeWithRelativePaths(t *testing.T) {
	_, clone, _ := remoteRepos(t)
	dir := t.TempDir()
	wt := filepath.Join(dir, "wt")
	gitIn(t, clone, "-c", "worktree.useRelativePaths=true", "worktree", "add", "-q", "-b", "feat", wt)

	if _, err := Trash(wt, filepath.Join(dir, ".trash"), "backend-feat", trashNow); err != nil {
		t.Fatal(err)
	}
	if list := gitIn(t, clone, "worktree", "list", "--porcelain"); strings.Contains(list, "wt") {
		t.Errorf("git still lists the worktree:\n%s", list)
	}
	gitIn(t, clone, "branch", "-D", "feat")
}

func TestTrashFailsRatherThanHangingOnANameTooLong(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x")
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Trash(p, filepath.Join(dir, ".trash"), strings.Repeat("a", 300), trashNow)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("no error for a 300-character name")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Trash hangs on a name too long for the disk")
	}
	if _, err := os.Stat(p); err != nil {
		t.Errorf("the folder moved: %v", err)
	}
}

func trashEntry(t *testing.T, trash, name string, files ...string) string {
	t.Helper()
	p := filepath.Join(trash, name)
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(p, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, f), []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	es, _ := os.ReadDir(dir)
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

func TestPurgeEmptiesTheTrash(t *testing.T) {
	trash := t.TempDir()
	trashEntry(t, trash, "backend-a-1", "x/y/z.txt", "top.txt")
	trashEntry(t, trash, "frontend-b-1", "node_modules/p/index.js")
	var log strings.Builder

	busy, err := Purge(trash, &log)
	if busy || err != nil {
		t.Fatalf("busy %v, err %v", busy, err)
	}
	if got := strings.Join(entries(t, trash), " "); got != ".lock" {
		t.Errorf("left %q, want only .lock", got)
	}
	for _, n := range []string{"backend-a-1", "frontend-b-1"} {
		if !strings.Contains(log.String(), n) {
			t.Errorf("the log doesn't name %s:\n%s", n, log.String())
		}
	}
}

func TestPurgeDeletesReadOnlyFolders(t *testing.T) {
	trash := t.TempDir()
	p := trashEntry(t, trash, "backend-ro-1", "a/b/file")
	if err := os.Chmod(filepath.Join(p, "a", "b"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(p, "a", "b"), 0o755) }) // best-effort: lets TempDir cleanup remove it

	if _, err := Purge(trash, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Errorf("%s survived: %v", p, err)
	}
}

func TestPurgeNeverFollowsSymlinks(t *testing.T) {
	dir := t.TempDir()
	trash, outside := filepath.Join(dir, ".trash"), filepath.Join(dir, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := trashEntry(t, trash, "backend-links-1", "node_modules/real.js")
	if err := os.Symlink(outside, filepath.Join(p, "node_modules", "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(trash, "a-link-entry")); err != nil {
		t.Fatal(err)
	}

	if _, err := Purge(trash, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep.txt")); err != nil {
		t.Errorf("deleted through a link: %v", err)
	}
	if got := strings.Join(entries(t, trash), " "); got != ".lock" {
		t.Errorf("left %q, want only .lock", got)
	}
}

func TestPurgeIsBusyWhileAnotherHoldsTheLock(t *testing.T) {
	trash := t.TempDir()
	p := trashEntry(t, trash, "backend-a-1", "f")
	f, err := os.OpenFile(filepath.Join(trash, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }() // only holds the flock
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}

	busy, err := Purge(trash, &strings.Builder{})
	if !busy || err != nil {
		t.Errorf("busy %v, err %v; want busy", busy, err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Errorf("deleted while another held the lock: %v", err)
	}
}

// A removal can land after a purge finds the trash empty but before it lets
// go of the lock: the purge started for it finds that one busy and leaves
// the entry to it.
func TestPurgeDeletesAnEntryThatArrivesAsItFinishes(t *testing.T) {
	trash := t.TempDir()
	trashEntry(t, trash, "backend-a-1", "f")
	var late string
	finishing = func() {
		if late != "" {
			return
		}
		late = trashEntry(t, trash, "backend-late-1", "f")
		if busy, _ := Purge(trash, &strings.Builder{}); !busy {
			t.Error("the purge started for the late entry wasn't busy")
		}
	}
	t.Cleanup(func() { finishing = func() {} })

	if busy, err := Purge(trash, &strings.Builder{}); busy || err != nil {
		t.Fatalf("busy %v, err %v", busy, err)
	}
	if _, err := os.Lstat(late); !os.IsNotExist(err) {
		t.Errorf("the entry that arrived as the purge finished is still there: %v", err)
	}
}

func TestPurgeRetriesAnEntryThatFailsOnce(t *testing.T) {
	retryDelay = 300 * time.Millisecond
	t.Cleanup(func() { retryDelay = 5 * time.Second })
	trash := t.TempDir()
	p := trashEntry(t, trash, "backend-busy-1", "locked.txt")
	// An undeletable file stands in for a process still writing into the
	// folder; it's let go before the retry.
	locked := filepath.Join(p, "locked.txt")
	if err := syscall.Chflags(locked, 0x2); err != nil { // UF_IMMUTABLE
		t.Skip("chflags:", err)
	}
	t.Cleanup(func() { _ = syscall.Chflags(locked, 0) })                               // best-effort: the purge normally cleared it already
	go func() { time.Sleep(100 * time.Millisecond); _ = syscall.Chflags(locked, 0) }() // a failure shows up as the purge failing

	if _, err := Purge(trash, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Errorf("%s wasn't retried: %v", p, err)
	}
}

// A repository's main checkout holds every branch, stash and reflog: wisp
// never deletes one.
func TestTrashRefusesAMainCheckout(t *testing.T) {
	_, clone, _ := remoteRepos(t)
	trash := filepath.Join(t.TempDir(), ".trash")

	if _, err := Trash(clone, trash, "backend-clone", trashNow); err == nil || !strings.Contains(err.Error(), "main checkout") {
		t.Errorf("err = %v, want one saying it's a main checkout", err)
	}
	if _, err := os.Stat(filepath.Join(clone, ".git", "HEAD")); err != nil {
		t.Errorf("the repository moved: %v", err)
	}
}

func TestIsLinkedIsTrueOnlyForALinkedWorktree(t *testing.T) {
	_, clone, _ := remoteRepos(t)
	wt := filepath.Join(t.TempDir(), "wt")
	gitIn(t, clone, "worktree", "add", "-q", "-b", "feat", wt)
	if IsLinked(clone) {
		t.Error("the main checkout counts as a linked worktree")
	}
	if !IsLinked(wt) {
		t.Error("a linked worktree doesn't count")
	}
	if IsLinked(t.TempDir()) {
		t.Error("a plain folder counts")
	}
}
