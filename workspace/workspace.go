// Package workspace stores workspace records in ws.db.
//
// A workspace is identified by repo plus name (backend/ENG-3794), with a
// stable id behind it. Each lone workspace points at its own sessions row,
// which holds what its tmux session is built from.
package workspace

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"ws/store"
)

type Workspace struct {
	ID           string
	SessionID    string
	Name         string
	Repo         string // github.com/acme/backend
	RepoName     string // backend
	WorktreePath string
	CreatedAt    time.Time
	Archived     bool
	Adopted      bool
	Missing      bool      // its worktree folder is gone
	Number       int       // WS_NUMBER, given at first setup; 0 until then
	LastActivity time.Time // the last status change or focus in its session
}

// Qualified is the name that always works: repo/name.
func (w *Workspace) Qualified() string {
	if w.RepoName == "" {
		return w.Name
	}
	return w.RepoName + "/" + w.Name
}

// SessionName returns the tmux session name for this workspace.
func (w *Workspace) SessionName() string { return w.Qualified() }

var validName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func ValidateName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("invalid workspace name '%s': must contain only alphanumeric characters, hyphens, and underscores", name)
	}
	return nil
}

// Create inserts the workspace and its session row in one transaction,
// filling in ID and SessionID.
func Create(st *store.Store, w *Workspace) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var n int
	if err := tx.QueryRow("SELECT COUNT(*) FROM workspaces WHERE repo = ? AND name = ?", w.Repo, w.Name).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("workspace '%s' already exists", w.Qualified())
	}

	sessionID, id := store.NewID(), store.NewID()
	if _, err := tx.Exec("INSERT INTO sessions (id, tmux_name, folder, stopped) VALUES (?, ?, ?, ?)",
		sessionID, w.SessionName(), w.WorktreePath, w.Archived); err != nil {
		return fmt.Errorf("session for '%s': %w", w.Qualified(), err)
	}
	if _, err := tx.Exec(`INSERT INTO workspaces
		(id, session_id, repo, repo_name, name, path, archived, adopted, missing, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, sessionID, w.Repo, w.RepoName, w.Name, w.WorktreePath,
		w.Archived, w.Adopted, w.Missing, store.Stamp(w.CreatedAt)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	w.ID, w.SessionID = id, sessionID
	return nil
}

const columns = `id, session_id, repo, repo_name, name, path, archived, adopted, missing, created_at,
	(SELECT COALESCE(number, 0) FROM sessions WHERE sessions.id = workspaces.session_id),
	COALESCE(last_activity_at, '')`

func scan(row interface{ Scan(...any) error }) (*Workspace, error) {
	var w Workspace
	var created, activity string
	if err := row.Scan(&w.ID, &w.SessionID, &w.Repo, &w.RepoName, &w.Name, &w.WorktreePath,
		&w.Archived, &w.Adopted, &w.Missing, &created, &w.Number, &activity); err != nil {
		return nil, err
	}
	if activity != "" {
		w.LastActivity, _ = time.Parse(time.RFC3339Nano, activity)
	}
	t, err := time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return nil, fmt.Errorf("workspace %s: bad created_at %q", w.ID, created)
	}
	w.CreatedAt = t
	return &w, nil
}

func query(st *store.Store, where string, args ...any) ([]*Workspace, error) {
	rows, err := st.DB.Query("SELECT "+columns+" FROM workspaces "+where+" ORDER BY repo_name, name", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Workspace
	for rows.Next() {
		w, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// Resolve finds a workspace by its qualified name (backend/X), or by a bare
// name: in currentRepo first, then the only match anywhere. An ambiguous
// bare name is an error that lists the matches.
func Resolve(st *store.Store, name, currentRepo string) (*Workspace, error) {
	if repoName, bare, ok := strings.Cut(name, "/"); ok {
		w, err := scan(st.DB.QueryRow("SELECT "+columns+" FROM workspaces WHERE repo_name = ? AND name = ?", repoName, bare))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("workspace '%s' not found", name)
		}
		return w, err
	}
	matches, err := query(st, "WHERE name = ?", name)
	if err != nil {
		return nil, err
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("workspace '%s' not found", name)
	case 1:
		return matches[0], nil
	}
	var names []string
	for _, w := range matches {
		if w.RepoName == currentRepo {
			return w, nil
		}
		names = append(names, w.Qualified())
	}
	return nil, fmt.Errorf("'%s' is in more than one repo; use one of: %s", name, strings.Join(names, ", "))
}

// List returns every workspace, sorted by qualified name.
func List(st *store.Store) ([]*Workspace, error) { return query(st, "") }

// Delete removes the workspace's rows, and its session row once no
// workspace uses it.
func Delete(st *store.Store, w *Workspace) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM setup_runs WHERE workspace_id = ?", w.ID); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM workspaces WHERE id = ?", w.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE id = ?
		AND NOT EXISTS (SELECT 1 FROM workspaces WHERE session_id = ?)`, w.SessionID, w.SessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetArchived archives or brings back every workspace of a session.
func SetArchived(st *store.Store, sessionID string, archived bool) error {
	_, err := st.DB.Exec(`UPDATE workspaces SET archived = ? WHERE session_id = ?`, archived, sessionID)
	return err
}

// Touch records activity in a session's workspaces; an older time than
// the one recorded changes nothing.
func Touch(st *store.Store, sessionID string, at time.Time) error {
	stamp := store.Stamp(at)
	_, err := st.DB.Exec(`UPDATE workspaces SET last_activity_at = ?
		WHERE session_id = ? AND (last_activity_at IS NULL OR last_activity_at < ?)`, stamp, sessionID, stamp)
	return err
}

// DormantAfter is how long a workspace with no session goes untouched
// before it's dormant.
const DormantAfter = 30 * 24 * time.Hour

// Dormant reports whether a workspace has had no session and no activity
// (status, focus or commit) for longer than after. With nothing known it
// isn't.
func Dormant(now time.Time, after time.Duration, live bool, activity, lastCommit time.Time) bool {
	if live {
		return false
	}
	latest := activity
	if lastCommit.After(latest) {
		latest = lastCommit
	}
	return !latest.IsZero() && now.Sub(latest) > after
}
