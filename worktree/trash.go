package worktree

import (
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
)

// Trash moves a worktree (or any folder) into trashDir, for Purge to
// delete later, and makes git forget the worktree, so its branch is free.
// A rename on the same disk is instant, however many files the folder
// holds. It returns where the folder went; on error nothing has moved.
func Trash(path, trashDir, label string, now time.Time) (string, error) {
	admin := adminDir(path)
	if err := os.MkdirAll(trashDir, 0o755); err != nil {
		return "", err
	}
	base := filepath.Join(trashDir, label+"-"+now.Format("20060102-150405"))
	dest := base
	for i := 2; ; i++ {
		if _, err := os.Lstat(dest); os.IsNotExist(err) {
			break
		}
		dest = fmt.Sprintf("%s-%d", base, i)
	}
	if err := os.Rename(path, dest); err != nil {
		return "", err
	}
	if admin != "" {
		os.RemoveAll(admin)
	}
	return dest, nil
}

// adminDir is the worktree's folder in the repo's .git/worktrees, read
// from its .git file, before the worktree moves, and only when that
// folder points back at this worktree: one that belongs to another worktree is never returned.
func adminDir(path string) string {
	b, err := os.ReadFile(filepath.Join(path, ".git"))
	if err != nil {
		return "" // not a linked worktree (a folder, or a main checkout)
	}
	admin, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if !ok {
		return ""
	}
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(path, admin)
	}
	back, err := os.ReadFile(filepath.Join(admin, "gitdir"))
	if err != nil {
		return ""
	}
	// Compared with symlinks resolved: git records real paths.
	want, err1 := filepath.EvalSymlinks(filepath.Join(path, ".git"))
	got, err2 := filepath.EvalSymlinks(strings.TrimSpace(string(back)))
	if err1 != nil || err2 != nil || want != got {
		return ""
	}
	return admin
}

// Purge deletes everything in trashDir, oldest first, logging one line
// per entry. Only one Purge runs at a time: while another holds
// trashDir/.lock, it returns busy and deletes nothing. It goes round
// again for entries that arrive (or survive) while it works, until a
// round finds nothing or deletes nothing. err is the first failure, once
// every entry has been tried.
func Purge(trashDir string, log io.Writer) (busy bool, err error) {
	lock, err := os.OpenFile(filepath.Join(trashDir, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // no trash
	}
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return true, nil
		}
		return false, err
	}
	var first error
	for {
		pending := trashEntries(trashDir)
		deleted := 0
		for _, p := range pending {
			if e := removeTree(p); e != nil {
				fmt.Fprintf(log, "%s %s: %v\n", time.Now().Format(time.RFC3339), p, e)
				if first == nil {
					first = e
				}
				continue
			}
			deleted++
			fmt.Fprintf(log, "%s %s: deleted\n", time.Now().Format(time.RFC3339), p)
		}
		if len(pending) == 0 || deleted == 0 {
			return false, first
		}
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
	filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			if fi, err := d.Info(); err == nil && fi.Mode().Perm()&0o700 != 0o700 {
				os.Chmod(path, fi.Mode().Perm()|0o700)
			}
		}
		return nil
	})
	return os.RemoveAll(p)
}
