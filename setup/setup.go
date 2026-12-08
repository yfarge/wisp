// Package setup runs a workspace's setup commands (pnpm install and the
// like), records each run in setup_runs with a log, and answers whether
// setup needs rerunning or has gone stale.
package setup

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"wisp/hook"
	"wisp/store"
	"wisp/workspace"
)

// Keep is how many runs (and their logs) are kept per workspace.
const Keep = 20

// Lockfiles are the files whose change makes setup stale.
var Lockfiles = []string{"pnpm-lock.yaml", "uv.lock"}

// Run is one setup run.
type Run struct {
	ID             int64
	WorkspaceID    string
	StartedAt      time.Time
	FinishedAt     *time.Time
	ExitCode       *int
	LogPath        string
	LockfileHashes map[string]string
}

// Finished reports whether the run got to the end, either way.
func (r *Run) Finished() bool { return r.FinishedAt != nil }

// Succeeded reports whether every command exited 0.
func (r *Run) Succeeded() bool { return r.ExitCode != nil && *r.ExitCode == 0 }

// LogDir is where setup logs go: logs/ beside wisp.db.
func LogDir(st *store.Store) string { return filepath.Join(filepath.Dir(st.Path), "logs") }

// Begin records a new run before it starts, so a run that dies half way
// still shows as unfinished.
func Begin(st *store.Store, w *workspace.Workspace) (int64, error) {
	dir := LogDir(st)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	now := time.Now()
	name := strings.ReplaceAll(w.Qualified(), "/", "--")
	logPath := filepath.Join(dir, fmt.Sprintf("setup-%s-%s-%s.log", name, now.Format("20060102-150405"), store.NewID()))
	tx, err := st.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// The first setup gives the workspace the lowest free number, picked and
	// taken in one transaction so two setups can't take the same one.
	if _, err := tx.Exec(`UPDATE sessions SET number = (
		  SELECT MIN(n) FROM (SELECT 1 AS n UNION ALL SELECT number + 1 FROM sessions WHERE number IS NOT NULL)
		  WHERE n NOT IN (SELECT number FROM sessions WHERE number IS NOT NULL))
		WHERE id = ? AND number IS NULL`, w.SessionID); err != nil {
		return 0, err
	}
	if err := tx.QueryRow(`SELECT COALESCE(number, 0) FROM sessions WHERE id = ?`, w.SessionID).Scan(&w.Number); err != nil {
		return 0, err
	}
	res, err := tx.Exec(
		`INSERT INTO setup_runs (workspace_id, started_at, log_path) VALUES (?, ?, ?)`,
		w.ID, store.Stamp(now), logPath)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// Execute runs the commands of run id in order, each under a heading,
// writing to out and to the run's log. It stops at the first failure. On
// success it records the lockfile hashes. The returned error is for wisp's
// own failures; a failing command shows in the run's exit code.
func Execute(st *store.Store, id int64, cmds []string, env hook.Env, out io.Writer) (*Run, error) {
	r, err := get(st, id)
	if err != nil {
		return nil, err
	}
	logf, err := os.OpenFile(r.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	w := io.MultiWriter(out, logf)

	code := 0
	started := time.Now()
	for _, c := range cmds {
		fmt.Fprintf(w, "\n\033[1m▶ %s\033[0m\n", c)
		cmd := hook.Command(c, env.WorktreePath, env)
		cmd.Stdout, cmd.Stderr = w, w
		cmd.Stdin = nil
		code = exitCode(cmd.Run(), w)
		if code != 0 {
			fmt.Fprintf(w, "\n\033[31m✗ %s failed (exit %d)\033[0m\n", c, code)
			break
		}
	}
	if code == 0 {
		fmt.Fprintf(w, "\n\033[32m✓ setup done in %s\033[0m\n", time.Since(started).Round(time.Second))
	}

	var hashes sql.NullString
	if code == 0 {
		b, _ := json.Marshal(LockfileHashes(env.WorktreePath))
		hashes = sql.NullString{String: string(b), Valid: true}
	}
	if _, err := st.DB.Exec(
		`UPDATE setup_runs SET finished_at = ?, exit_code = ?, lockfile_hashes = ? WHERE id = ?`,
		store.Now(), code, hashes, id); err != nil {
		return nil, err
	}
	if err := prune(st, r.WorkspaceID); err != nil {
		fmt.Fprintf(out, "wisp: warning: pruning old setup runs: %v\n", err)
	}
	return get(st, id)
}

func exitCode(err error, w io.Writer) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if c := ee.ExitCode(); c > 0 {
			return c
		}
		return 1 // killed by a signal
	}
	fmt.Fprintf(w, "%v\n", err)
	return 127
}

// LockfileHashes hashes the lockfiles present in dir.
func LockfileHashes(dir string) map[string]string {
	h := map[string]string{}
	for _, name := range Lockfiles {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		sum := sha256.Sum256(data)
		h[name] = hex.EncodeToString(sum[:])
	}
	return h
}

// Latest is the workspace's most recent run, or nil.
func Latest(st *store.Store, workspaceID string) (*Run, error) {
	var id int64
	err := st.DB.QueryRow(
		`SELECT id FROM setup_runs WHERE workspace_id = ? ORDER BY id DESC LIMIT 1`, workspaceID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return get(st, id)
}

// LatestSuccess is the workspace's most recent successful run, or nil.
func LatestSuccess(st *store.Store, workspaceID string) (*Run, error) {
	var id int64
	err := st.DB.QueryRow(
		`SELECT id FROM setup_runs WHERE workspace_id = ? AND exit_code = 0 ORDER BY id DESC LIMIT 1`, workspaceID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return get(st, id)
}

// State is where a workspace's latest setup stands.
type State int

const (
	NotRun    State = iota // wisp never ran it: imported workspaces were set up by the old hooks
	Succeeded              // every command exited 0
	Running                // in its setup window, or in a terminal by wisp setup
	Failed                 // a command failed
	Died                   // it never finished, and nothing is running it any more
)

func (s State) String() string {
	return [...]string{"not run", "succeeded", "running", "failed", "died"}[s]
}

// StateOf is where a workspace's latest setup stands, and that run (nil
// when NotRun). A run that never finished is Running while something
// still runs it: its setup window (windowOpen, which also covers the
// moment before the window's process starts) or a process holding Lock.
// Otherwise it Died, with tmux or the machine. This is the one place the
// picker, wisp info and resume learn it from.
func StateOf(st *store.Store, workspaceID string, windowOpen func() bool) (State, *Run) {
	r, err := Latest(st, workspaceID)
	switch {
	case err != nil || r == nil:
		return NotRun, nil
	case r.Succeeded():
		return Succeeded, r
	case r.Finished():
		return Failed, r
	case running(st, workspaceID) || windowOpen():
		return Running, r
	}
	return Died, r
}

// NeedsRerun reports whether the latest run failed or died, leaving the
// setup window to the caller. A workspace with no runs doesn't: imported
// ones were set up by the old hooks.
func NeedsRerun(st *store.Store, workspaceID string) bool {
	s, _ := StateOf(st, workspaceID, func() bool { return false })
	return s == Failed || s == Died
}

// ErrRunning is Lock's answer when setup is already running.
var ErrRunning = errors.New("setup is already running")

// Lock marks a workspace's setup as running until release is called or
// the process exits (the kernel drops the lock with it), so a second wisp
// setup can't start beside it, and StateOf can tell a run still going
// from one that died. Whoever runs the commands holds it.
func Lock(st *store.Store, workspaceID string) (release func(), err error) {
	if err := os.MkdirAll(LogDir(st), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath(st, workspaceID), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrRunning
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

// running reports whether a process holds the workspace's setup lock.
func running(st *store.Store, workspaceID string) bool {
	release, err := Lock(st, workspaceID)
	if err != nil {
		return errors.Is(err, ErrRunning)
	}
	release()
	return false
}

func lockPath(st *store.Store, workspaceID string) string {
	return filepath.Join(LogDir(st), "setup-"+workspaceID+".lock")
}

// Stale reports whether a lockfile changed since the last successful run.
func Stale(st *store.Store, w *workspace.Workspace) (bool, error) {
	r, err := LatestSuccess(st, w.ID)
	if err != nil || r == nil {
		return false, err
	}
	now := LockfileHashes(w.WorktreePath)
	if len(now) != len(r.LockfileHashes) {
		return true, nil
	}
	for k, v := range now {
		if r.LockfileHashes[k] != v {
			return true, nil
		}
	}
	return false, nil
}

// Wait blocks until the workspace's latest run succeeds. With no runs it
// returns at once. A failed run keeps it waiting for the retry.
func Wait(st *store.Store, workspaceID string, poll time.Duration, out io.Writer) error {
	said := ""
	for {
		r, err := Latest(st, workspaceID)
		if err != nil {
			return err
		}
		if r == nil || r.Succeeded() {
			return nil
		}
		msg := "wisp: waiting for setup to finish…"
		if r.Finished() {
			msg = "wisp: setup failed; waiting for it to be rerun (see the setup window)…"
		}
		if msg != said {
			fmt.Fprintln(out, msg)
			said = msg
		}
		time.Sleep(poll)
	}
}

func get(st *store.Store, id int64) (*Run, error) {
	var (
		r                Run
		started          string
		finished, hashes sql.NullString
		code             sql.NullInt64
	)
	err := st.DB.QueryRow(
		`SELECT id, workspace_id, started_at, finished_at, exit_code, log_path, lockfile_hashes
		 FROM setup_runs WHERE id = ?`, id).
		Scan(&r.ID, &r.WorkspaceID, &started, &finished, &code, &r.LogPath, &hashes)
	if err != nil {
		return nil, fmt.Errorf("setup run %d: %w", id, err)
	}
	r.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
	if finished.Valid {
		t, _ := time.Parse(time.RFC3339Nano, finished.String)
		r.FinishedAt = &t
	}
	if code.Valid {
		c := int(code.Int64)
		r.ExitCode = &c
	}
	r.LockfileHashes = map[string]string{}
	if hashes.Valid {
		_ = json.Unmarshal([]byte(hashes.String), &r.LockfileHashes)
	}
	return &r, nil
}

// prune keeps the last Keep runs of a workspace and deletes older logs.
func prune(st *store.Store, workspaceID string) error {
	rows, err := st.DB.Query(
		`SELECT id, log_path FROM setup_runs WHERE workspace_id = ? ORDER BY id DESC LIMIT -1 OFFSET ?`,
		workspaceID, Keep)
	if err != nil {
		return err
	}
	type old struct {
		id  int64
		log string
	}
	var olds []old
	for rows.Next() {
		var o old
		if err := rows.Scan(&o.id, &o.log); err != nil {
			rows.Close()
			return err
		}
		olds = append(olds, o)
	}
	rows.Close()
	for _, o := range olds {
		if _, err := st.DB.Exec(`DELETE FROM setup_runs WHERE id = ?`, o.id); err != nil {
			return err
		}
		os.Remove(o.log)
	}
	return nil
}

// RemoveLogs deletes the logs of all a workspace's runs, for wisp remove
// (which deletes the rows with the workspace).
func RemoveLogs(st *store.Store, workspaceID string) error {
	rows, err := st.DB.Query(`SELECT log_path FROM setup_runs WHERE workspace_id = ?`, workspaceID)
	if err != nil {
		return err
	}
	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return err
		}
		paths = append(paths, p)
	}
	rows.Close()
	for _, p := range paths {
		os.Remove(p)
	}
	os.Remove(lockPath(st, workspaceID))
	return nil
}
