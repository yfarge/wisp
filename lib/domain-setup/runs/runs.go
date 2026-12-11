package runs

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
)

// Keep is how many runs (and their logs) are kept per worktree.
const Keep = 20

// Lockfiles are the files whose change makes setup stale.
var Lockfiles = []string{"pnpm-lock.yaml", "uv.lock"}

// Run is one setup run.
type Run struct {
	ID             int64
	WorktreeID     string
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
func LogDir(st *sqlite.Store) string { return filepath.Join(filepath.Dir(st.Path), "logs") }

// Target is the worktree a run is for.
type Target struct {
	ID     string // the worktree's id
	TaskID string
	Label  string // <repo>/<name>, as task.Worktree.Qualified()
	Path   string
	Number int // WISP_NUMBER; Begin fills it in
}

// Begin records a new run before it starts, so a run that dies half way
// still shows as unfinished.
func Begin(st *sqlite.Store, t *Target) (int64, error) {
	dir := LogDir(st)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	now := time.Now()
	name := strings.ReplaceAll(t.Label, "/", "--")
	logPath := filepath.Join(dir, fmt.Sprintf("setup-%s-%s-%s.log", name, now.Format("20060102-150405"), qid.NewDisplayID()))
	tx, err := st.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	// The first setup gives the task the lowest free number; Take picks and
	// writes it in this transaction so two setups can't take the same one.
	if t.Number, err = ports.Take(tx, t.TaskID, now); err != nil {
		return 0, err
	}
	res, err := tx.Exec(
		`INSERT INTO setup_run (worktree_id, started_at, log_path) VALUES (?, ?, ?)`,
		t.ID, sqlite.Stamp(now), logPath)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// SetPane records the pane of the setup window run id runs in, as the
// window starts it. A setup window's status shows the newest run recorded
// in its pane.
func SetPane(st *sqlite.Store, id int64, paneID string) error {
	_, err := st.DB.Exec(`UPDATE setup_run SET pane_id = ? WHERE id = ?`, paneID, id)
	return err
}

// Execute runs the commands of run id in order, each under a heading,
// writing to out and to the run's log. It stops at the first failure. On
// success it records the lockfile hashes. The returned error is for wisp's
// own failures; a failing command shows in the run's exit code.
func Execute(st *sqlite.Store, id int64, cmds []string, env scripts.Env, out io.Writer) (*Run, error) {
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
		code = exitCode(scripts.RunCommand(c, env.WorktreePath, env, w), w)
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
		`UPDATE setup_run SET finished_at = ?, exit_code = ?, lockfile_hashes = ? WHERE id = ?`,
		sqlite.Now(), code, hashes, id); err != nil {
		return nil, err
	}
	if err := prune(st, r.WorktreeID); err != nil {
		fmt.Fprintf(out, "wisp: warning: pruning old setup runs: %v\n", err)
	}
	return get(st, id)
}

func exitCode(err error, w io.Writer) int {
	if err == nil {
		return 0
	}
	if c, ok := scripts.ExitCode(err); ok {
		if c > 0 {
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

// Latest is the worktree's most recent run, or nil.
func Latest(st *sqlite.Store, worktreeID string) (*Run, error) {
	var id int64
	err := st.DB.QueryRow(
		`SELECT id FROM setup_run WHERE worktree_id = ? ORDER BY id DESC LIMIT 1`, worktreeID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return get(st, id)
}

// LatestSuccess is the worktree's most recent successful run, or nil.
func LatestSuccess(st *sqlite.Store, worktreeID string) (*Run, error) {
	var id int64
	err := st.DB.QueryRow(
		`SELECT id FROM setup_run WHERE worktree_id = ? AND exit_code = 0 ORDER BY id DESC LIMIT 1`, worktreeID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return get(st, id)
}

// State is where a worktree's latest setup stands.
type State int

const (
	NotRun    State = iota // wisp never ran it: imported worktrees were set up by the old hooks
	Succeeded              // every command exited 0
	Running                // in its setup window, or in a terminal by wisp setup
	Failed                 // a command failed
	Died                   // it never finished, and nothing is running it any more
)

func (s State) String() string {
	return [...]string{"not run", "succeeded", "running", "failed", "died"}[s]
}

// StateOf is where a worktree's latest setup stands, and that run (nil
// when NotRun). A run that never finished is Running while something
// still runs it: its setup window (windowOpen, which also covers the
// moment before the window's process starts) or a process holding Lock.
// Otherwise it Died, with tmux or the machine. This is the one place the
// picker, wisp info and resume learn it from.
func StateOf(st *sqlite.Store, worktreeID string, windowOpen func() bool) (State, *Run) {
	r, err := Latest(st, worktreeID)
	switch {
	case err != nil || r == nil:
		return NotRun, nil
	case r.Succeeded():
		return Succeeded, r
	case r.Finished():
		return Failed, r
	case running(st, worktreeID) || windowOpen():
		return Running, r
	}
	return Died, r
}

// NeedsRerun reports whether the latest run failed or died, leaving the
// setup window to the caller. A worktree with no runs doesn't: imported
// ones were set up by the old hooks.
func NeedsRerun(st *sqlite.Store, worktreeID string) bool {
	s, _ := StateOf(st, worktreeID, func() bool { return false })
	return s == Failed || s == Died
}

// ErrRunning is Lock's answer when setup is already running.
var ErrRunning = errors.New("setup is already running")

// Lock marks a worktree's setup as running until release is called or
// the process exits (the kernel drops the lock with it), so a second wisp
// setup can't start beside it, and StateOf can tell a run still going
// from one that died. Whoever runs the commands holds it.
func Lock(st *sqlite.Store, worktreeID string) (release func(), err error) {
	if err := os.MkdirAll(LogDir(st), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath(st, worktreeID), os.O_CREATE|os.O_RDWR, 0o600)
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

// running reports whether a process holds the worktree's setup lock.
func running(st *sqlite.Store, worktreeID string) bool {
	release, err := Lock(st, worktreeID)
	if err != nil {
		return errors.Is(err, ErrRunning)
	}
	release()
	return false
}

// lockPath is named by the worktree's display id, which is the id a build
// from before qids named it by, so a setup running across an upgrade keeps
// its lock. An id that isn't a qid has no display id and names it itself.
func lockPath(st *sqlite.Store, worktreeID string) string {
	name := qid.Qid(worktreeID).DisplayID()
	if name == "" {
		name = worktreeID
	}
	return filepath.Join(LogDir(st), "setup-"+name+".lock")
}

// Stale reports whether a lockfile changed since the last successful run.
func Stale(st *sqlite.Store, t *Target) (bool, error) {
	r, err := LatestSuccess(st, t.ID)
	if err != nil || r == nil {
		return false, err
	}
	now := LockfileHashes(t.Path)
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

// Wait blocks until the worktree's latest run succeeds. With no runs it
// returns at once. A failed run keeps it waiting for the retry.
func Wait(st *sqlite.Store, worktreeID string, poll time.Duration, out io.Writer) error {
	said := ""
	for {
		r, err := Latest(st, worktreeID)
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

func get(st *sqlite.Store, id int64) (*Run, error) {
	var (
		r                Run
		started          string
		finished, hashes sql.NullString
		code             sql.NullInt64
	)
	err := st.DB.QueryRow(
		`SELECT id, worktree_id, started_at, finished_at, exit_code, log_path, lockfile_hashes
		 FROM setup_run WHERE id = ?`, id).
		Scan(&r.ID, &r.WorktreeID, &started, &finished, &code, &r.LogPath, &hashes)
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

// prune keeps the last Keep runs of a worktree and deletes older logs.
func prune(st *sqlite.Store, worktreeID string) error {
	rows, err := st.DB.Query(
		`SELECT id, log_path FROM setup_run WHERE worktree_id = ? ORDER BY id DESC LIMIT -1 OFFSET ?`,
		worktreeID, Keep)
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
		if _, err := st.DB.Exec(`DELETE FROM setup_run WHERE id = ?`, o.id); err != nil {
			return err
		}
		os.Remove(o.log)
	}
	return nil
}

// DeleteFor deletes a worktree's runs in the caller's transaction; their
// status rows go with them (status.setup_run_id cascades). Logs are
// RemoveLogs' job, before the transaction.
func DeleteFor(tx sqlite.Execer, worktreeID string) error {
	_, err := tx.Exec(`DELETE FROM setup_run WHERE worktree_id = ?`, worktreeID)
	return err
}

// RemoveLogs deletes the logs of all a worktree's runs, for wisp remove
// (which deletes the rows through DeleteFor).
func RemoveLogs(st *sqlite.Store, worktreeID string) error {
	rows, err := st.DB.Query(`SELECT log_path FROM setup_run WHERE worktree_id = ?`, worktreeID)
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
	os.Remove(lockPath(st, worktreeID))
	return nil
}
