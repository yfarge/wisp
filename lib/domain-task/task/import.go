package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"wisp/lib/gateway/sqlite"
)

// LegacyDir is where wisp kept one JSON file per worktree before wisp.db.
// WISP_STATE_DIR overrides it, as it did for the JSON records.
func LegacyDir() string {
	if d := os.Getenv("WISP_STATE_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "wisp", "workspaces")
}

type legacyRecord struct {
	Name         string    `json:"name"`
	Repo         string    `json:"repo"`
	RepoName     string    `json:"repo_name"`
	WorktreePath string    `json:"worktree_path"`
	CreatedAt    time.Time `json:"created_at"`
}

// ImportReport says what an import did, or would do on a dry run.
type ImportReport struct {
	Imported []string // qualified names
	Skipped  []string // already in the database
	Missing  []string // imported, but their worktree folder is gone
	MovedTo  string   // where the JSON folder went, "" if it stayed
}

// Import copies the JSON records in dir into the database through save,
// flags those whose worktree is gone, then moves dir aside to dir.bak.
// It's safe to run twice: records already in the database are skipped. A
// dry run reports what it would do and changes nothing.
//
// On the first run several wisp processes may start at once: one imports,
// and the others wait for it, then find dir moved aside and do nothing.
func Import(st *sqlite.Store, dir string, worktreeExists func(string) bool, save func(*Worktree) error, dryRun bool) (ImportReport, error) {
	var rep ImportReport
	if !dryRun {
		// The lock is on the folder itself, so it moves aside with it and
		// leaves nothing behind.
		lock, err := os.Open(dir)
		if errors.Is(err, os.ErrNotExist) {
			return rep, nil
		}
		if err != nil {
			return rep, err
		}
		defer lock.Close() // and with it the lock
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
			return rep, err
		}
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return rep, nil
	}
	if err != nil {
		return rep, err
	}

	var records []legacyRecord
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return rep, err
		}
		var r legacyRecord
		if err := json.Unmarshal(data, &r); err != nil {
			return rep, fmt.Errorf("%s: %w", e.Name(), err)
		}
		if r.RepoName == "" {
			r.RepoName = filepath.Base(filepath.Dir(r.WorktreePath))
		}
		records = append(records, r)
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].RepoName+"/"+records[i].Name < records[j].RepoName+"/"+records[j].Name
	})

	for _, r := range records {
		w := &Worktree{
			Name:      r.Name,
			Repo:      r.Repo,
			RepoName:  r.RepoName,
			Path:      r.WorktreePath,
			CreatedAt: r.CreatedAt,
			Missing:   !worktreeExists(r.WorktreePath),
		}
		if existing, _ := ResolveWorktree(st, w.Qualified(), ""); existing != nil {
			rep.Skipped = append(rep.Skipped, w.Qualified())
			continue
		}
		if !dryRun {
			if err := save(w); err != nil {
				return rep, err
			}
		}
		rep.Imported = append(rep.Imported, w.Qualified())
		if w.Missing {
			rep.Missing = append(rep.Missing, w.Qualified())
		}
	}

	if dryRun {
		return rep, nil
	}
	target := strings.TrimRight(dir, "/") + ".bak"
	if _, err := os.Stat(target); err == nil {
		target += "-" + time.Now().Format("20060102-150405")
	}
	if err := os.Rename(dir, target); err != nil {
		return rep, fmt.Errorf("records imported, but moving %s aside failed: %w", dir, err)
	}
	rep.MovedTo = target
	return rep, nil
}

// AdoptReport says what Adopt did, or would do on a dry run.
type AdoptReport struct {
	Adopted []string // qualified names
	BadName []string // folders whose name can't be a task's
}

// Adopt records each worktree under root/<repo>/<name> that has no record,
// through save, as an archived worktree with no running session, setup or
// number, so cleanup sees it and goes through wisp prune's checks.
// Worktrees elsewhere are left alone. It's safe to run again.
func Adopt(st *sqlite.Store, root string, isWorktree func(string) bool, repoOf func(string) string, save func(*Worktree) error, dryRun bool) (AdoptReport, error) {
	var rep AdoptReport
	all, err := List(st)
	if err != nil {
		return rep, err
	}
	recorded := map[string]bool{}
	for _, w := range all {
		recorded[filepath.Clean(w.Path)] = true
	}
	repos, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return rep, nil
		}
		return rep, err
	}
	for _, r := range repos {
		// Skip folders such as .trash, which holds removed worktrees.
		if !r.IsDir() || strings.HasPrefix(r.Name(), ".") {
			continue
		}
		names, err := os.ReadDir(filepath.Join(root, r.Name()))
		if err != nil {
			continue
		}
		for _, n := range names {
			path := filepath.Join(root, r.Name(), n.Name())
			if !n.IsDir() || recorded[path] || !isWorktree(path) {
				continue
			}
			w := &Worktree{Name: n.Name(), Repo: repoOf(path), RepoName: r.Name(), Path: path, Archived: true, Adopted: true}
			if ValidateName(w.Name) != nil {
				rep.BadName = append(rep.BadName, w.Qualified())
				continue
			}
			if fi, err := n.Info(); err == nil {
				w.CreatedAt = fi.ModTime().UTC()
			}
			if existing, _ := ResolveWorktree(st, w.Qualified(), ""); existing != nil {
				continue // the name is taken by a record elsewhere
			}
			if !dryRun {
				if err := save(w); err != nil {
					return rep, err
				}
			}
			rep.Adopted = append(rep.Adopted, w.Qualified())
		}
	}
	return rep, nil
}
