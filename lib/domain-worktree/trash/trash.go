package trash

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"wisp/lib/common/stdio"
	"wisp/lib/domain-worktree/worktree"
)

// Trash moves a worktree (or any folder) into trashDir, for Purge to
// delete later, and makes git forget the worktree, so its branch is free.
// A rename on the same disk is instant, however many files the folder
// holds. It returns where the folder went; on error nothing has moved.
func Trash(ctx context.Context, path, trashDir, label string, now time.Time) (string, error) {
	admin, err := adminDir(path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(trashDir, 0o755); err != nil {
		return "", err
	}
	base := filepath.Join(trashDir, label+"-"+now.Format("20060102-150405"))
	dest := base
	for i := 2; ; i++ {
		_, err := os.Lstat(dest)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return "", err // such as a name too long for the disk
		}
		dest = fmt.Sprintf("%s-%d", base, i)
	}
	if err := os.Rename(path, dest); err != nil {
		return "", err
	}
	if admin != "" {
		if err := os.RemoveAll(admin); err != nil {
			fmt.Fprintf(stdio.Stderr(ctx), "wisp: warning: git still lists %s; git worktree prune forgets it: %v\n", path, err)
		}
	}
	return dest, nil
}

// adminDir is the worktree's folder in the repo's .git/worktrees, read
// from its .git file before the worktree moves. It's "" for a folder that
// isn't a git checkout, or one git has lost track of (its admin folder is
// gone), and an error for a main checkout, which holds the whole
// repository. It's an error too when the admin folder doesn't
// point back at this worktree, so a worktree git would still have
// registered is never trashed, and another worktree's admin folder is
// never deleted.
func adminDir(path string) (string, error) {
	if worktree.IsMainCheckout(path) {
		return "", fmt.Errorf("%s is a repository's main checkout, not a worktree", path)
	}
	b, err := os.ReadFile(filepath.Join(path, ".git"))
	if err != nil {
		return "", nil // a plain folder
	}
	admin, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if !ok {
		return "", fmt.Errorf("%s/.git isn't a gitdir file", path)
	}
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(path, admin)
	}
	if _, err := os.Stat(admin); errors.Is(err, fs.ErrNotExist) {
		return "", nil // git has no record of it to keep or delete
	}
	back, err := os.ReadFile(filepath.Join(admin, "gitdir"))
	if err != nil {
		return "", fmt.Errorf("reading git's record of %s: %w", path, err)
	}
	// With worktree.useRelativePaths the record is relative to the admin
	// folder. Compared with symlinks resolved: git records real paths.
	backPath := strings.TrimSpace(string(back))
	if !filepath.IsAbs(backPath) {
		backPath = filepath.Join(admin, backPath)
	}
	want, err1 := filepath.EvalSymlinks(filepath.Join(path, ".git"))
	got, err2 := filepath.EvalSymlinks(backPath)
	if err1 != nil || err2 != nil || want != got {
		return "", fmt.Errorf("git's record of %s points at %s", path, backPath)
	}
	return admin, nil
}

// Purge deletes everything in trashDir, oldest first, logging one line
// per entry. Only one Purge runs at a time: while another holds
// trashDir/.lock, it returns busy and deletes nothing. It goes round
// again for entries that arrive (or survive) while it works; when a round
// deletes nothing, it waits retryDelay and tries once more. err is the
// first failure of the last round.
func Purge(trashDir string, log io.Writer) (busy bool, err error) {
	for {
		busy, err = purgeLocked(trashDir, log)
		if busy || err != nil || len(trashEntries(trashDir)) == 0 {
			return busy, err
		}
		// An entry landed after the last round found the trash empty but
		// before the lock was let go: the purge started for it found this
		// one busy and left it here, so this one goes again.
	}
}

// purgeLocked is Purge's work under the lock, which it lets go as it
// returns.
func purgeLocked(trashDir string, log io.Writer) (busy bool, err error) {
	lock, err := os.OpenFile(filepath.Join(trashDir, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // no trash
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = lock.Close() }() // only holds the flock; nothing written
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return true, nil
		}
		return false, err
	}
	retried := false
	for {
		pending := trashEntries(trashDir)
		if len(pending) == 0 {
			finishing()
			return false, nil
		}
		deleted := 0
		var first error
		for _, p := range pending {
			if e := removeTree(p); e != nil {
				_, _ = fmt.Fprintf(log, "%s %s: %v\n", time.Now().Format(time.RFC3339), p, e) // the log is best-effort; e is returned via first
				if first == nil {
					first = e
				}
				continue
			}
			deleted++
			_, _ = fmt.Fprintf(log, "%s %s: deleted\n", time.Now().Format(time.RFC3339), p) // best-effort log
		}
		if deleted > 0 {
			continue // round again: what's left, and what arrived meanwhile
		}
		if retried {
			return false, first
		}
		// Nothing would go: give whatever still writes into it (a dev
		// server stopping) a moment, then try once more.
		retried = true
		time.Sleep(retryDelay)
	}
}

// trashEntries lists trashDir's entries but .lock, oldest first.
func trashEntries(trashDir string) []string {
	es, _ := os.ReadDir(trashDir)
	type entry struct {
		path string
		mod  time.Time
	}
	var all []entry
	for _, e := range es {
		if e.Name() == ".lock" {
			continue
		}
		var mod time.Time
		if fi, err := e.Info(); err == nil {
			mod = fi.ModTime()
		}
		all = append(all, entry{filepath.Join(trashDir, e.Name()), mod})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].mod.Before(all[j].mod) })
	paths := make([]string, len(all))
	for i, e := range all {
		paths[i] = e.path
	}
	return paths
}

// removeTree deletes p without following symlinks. Folders are made
// writable first, since installers leave read-only ones (dr-xr-xr-x)
// whose entries can't otherwise be removed; WalkDir doesn't descend into
// links. os.RemoveAll then deletes relative to open folders, never
// through a link, even if the tree changes while it works.
func removeTree(p string) error {
	// The walk callback never returns an error, and a failed chmod is
	// best-effort: RemoveAll below reports whatever it leaves undeletable.
	_ = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			if fi, err := d.Info(); err == nil && fi.Mode().Perm()&0o700 != 0o700 {
				_ = os.Chmod(path, fi.Mode().Perm()|0o700)
			}
		}
		return nil
	})
	return os.RemoveAll(p)
}

// retryDelay is how long Purge waits before trying again the entries that
// failed, such as one a stopping dev server was still writing into.
var retryDelay = 5 * time.Second

// finishing runs when a purge has found the trash empty and still holds
// the lock; a test lands a removal there.
var finishing = func() {}
