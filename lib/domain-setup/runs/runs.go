package runs

import (
	"context"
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

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-setup/runs/internal/db"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// Keep is how many runs (and their logs) are kept per worktree.
const Keep = 20

// Lockfiles are the files whose change makes setup stale.
var Lockfiles = []string{"pnpm-lock.yaml", "uv.lock"}

// ID is a setup run's qid. Its display id is the 8 characters wisp
// prints.
type ID = qid.Of[qid.SetupRun]

// Run is one setup run.
type Run struct {
	ID             ID
	WorktreeID     worktree.ID
	PaneID         pane.ID // the setup window's pane, once Started recorded it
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
	ID     worktree.ID
	TaskID qid.Qid // stored without being interpreted
	Label  string  // <repo>/<name>, as task.Worktree.Qualified()
	Path   string
	Number int    // WISP_NUMBER; Begin fills it in
	Logs   string // the folder its log goes in, LogDir; Begin fills it in, BeginIn needs it
}

// Begin records a new run before it starts, so a run that dies half way
// still shows as unfinished.
func Begin(st *sqlite.Store, t *Target) (ID, error) {
	t.Logs = LogDir(st)
	tx, err := st.DB.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	id, _, err := begin(tx, t)
	if err != nil {
		return "", err
	}
	return id, tx.Commit()
}

// begin records a new run in tx, with its log in t.Logs, under a new qid.
// Its seq is the next, taken in tx (BEGIN IMMEDIATE), so it orders after
// every run begun before it, even in the same millisecond. took says it
// gave the task its number now.
func begin(tx sqlite.Tx, t *Target) (id ID, took bool, err error) {
	if err := os.MkdirAll(t.Logs, 0o700); err != nil {
		return "", false, err
	}
	now := time.Now()
	name := strings.ReplaceAll(t.Label, "/", "--")
	logPath := filepath.Join(t.Logs, fmt.Sprintf("setup-%s-%s-%s.log", name, now.Format("20060102-150405"), qid.NewDisplayID()))
	// The first setup gives the task the lowest free number; Take picks and
	// writes it in this transaction so two setups can't take the same one.
	if t.Number, took, err = ports.Take(tx, t.TaskID, now); err != nil {
		return "", false, err
	}
	id = qid.NewOf[qid.SetupRun](now)
	if err := db.New(tx).BeginRun(background, beginParams(id, t.ID, now, logPath)); err != nil {
		return "", false, err
	}
	return id, took, nil
}

// Started records, in tx, that run id starts running cmds, its script,
// in the setup window whose pane is paneID ("" for a run in a terminal,
// which has none). A setup window's status shows the newest run recorded
// in its pane.
func Started(tx sqlite.Tx, id ID, paneID pane.ID, cmds []string) error {
	q := db.New(tx)
	if err := q.SetRunScript(background, scriptParams(id, cmds)); err != nil {
		return err
	}
	if paneID == "" {
		return nil
	}
	return q.SetRunPane(background, setPaneParams(id, paneID))
}

// RunScript runs cmds in order, each under a heading, in env's worktree,
// with the environment of ctx's run (package stdio), writing to out and to
// the log at logPath, and stops at the first failure. It touches no store:
// the setup window's process runs it, and wispd records the run's start
// (Started) and end (Finished). It gives the exit code, 0 when every
// command succeeded; its error is for wisp's own failures.
func RunScript(ctx context.Context, cmds []string, env scripts.Env, logPath string, out io.Writer) (int, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return 0, err
	}
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer logf.Close()
	w := io.MultiWriter(out, logf)

	code := 0
	started := time.Now()
	for _, c := range cmds {
		fmt.Fprintf(w, "\n\033[1m▶ %s\033[0m\n", c)
		code = exitCode(scripts.RunCommand(ctx, c, env.WorktreePath, env, w), w)
		if code != 0 {
			fmt.Fprintf(w, "\n\033[31m✗ %s failed (exit %d)\033[0m\n", c, code)
			break
		}
	}
	if code == 0 {
		fmt.Fprintf(w, "\n\033[32m✓ setup done in %s\033[0m\n", time.Since(started).Round(time.Second))
	}
	return code, nil
}

// SetupFailed is the type of the event Finished records for a run that
// failed, with a FailedPayload. Its partition key is the run's id.
// domain-status consumes it: the run's setup window needs you.
const SetupFailed = "setup.failed"

// FailedPayload is a setup.failed event's payload: the run, the setup
// window's pane it ran in ("" for a run in a terminal), and its exit
// code.
type FailedPayload struct {
	SetupRun ID      `json:"setup_run"`
	PaneID   pane.ID `json:"pane_id,omitempty"`
	Exit     int     `json:"exit"`
}

func init() {
	log.Register(SetupFailed, func(payload json.RawMessage) string {
		var p FailedPayload
		_ = json.Unmarshal(payload, &p) // Append wrote it, so it is an object
		return string(p.SetupRun)
	})
}

// Finished records, in tx, that run id ended at at with exit code code,
// and on success the hashes of the lockfiles in dir, its worktree. A run
// that failed raises setup.failed (SetupFailed), as wisp itself. done is false
// when the run had finished already, and nothing is recorded: its end may
// come twice, posted and spooled.
func Finished(tx sqlite.Tx, id ID, code int, at time.Time, dir string) (done bool, err error) {
	q := db.New(tx)
	row, err := q.GetRun(background, string(id))
	if err != nil {
		return false, fmt.Errorf("setup run %s: %w", id.DisplayID(), err)
	}
	r := fromRow(row)
	if r.Finished() {
		return false, nil
	}
	var hashes map[string]string
	if code == 0 {
		hashes = LockfileHashes(dir)
	}
	if err := q.FinishRun(background, finishParams(id, at, code, hashes)); err != nil {
		return false, err
	}
	if code != 0 {
		p := FailedPayload{SetupRun: id, PaneID: r.PaneID, Exit: code}
		if _, err := log.Append(tx, SetupFailed, p, log.Source{Kind: actor.System, Pane: string(r.PaneID)}, at); err != nil {
			return false, err
		}
	}
	return true, nil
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
func Latest(st *sqlite.Store, worktreeID worktree.ID) (*Run, error) {
	row, err := db.New(st.DB).LatestRun(background, string(worktreeID))
	return runOrNil(row, err)
}

// LatestFor is each worktree's newest run, by worktree id; a worktree
// with no run is absent.
func LatestFor(q sqlite.Tx, ids []worktree.ID) (map[worktree.ID]Run, error) {
	rows, err := db.New(q).LatestRuns(background, idStrings(ids))
	return byWorktree(rows, err)
}

// LatestSuccessFor is each worktree's newest successful run, by worktree
// id; a worktree with none is absent.
func LatestSuccessFor(q sqlite.Tx, ids []worktree.ID) (map[worktree.ID]Run, error) {
	rows, err := db.New(q).LatestSuccessfulRuns(background, idStrings(ids))
	return byWorktree(rows, err)
}

func idStrings(ids []worktree.ID) []string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = string(id)
	}
	return s
}

// byWorktree reads one run per worktree, as LatestFor's queries give them.
func byWorktree(rows []db.SetupRun, err error) (map[worktree.ID]Run, error) {
	if err != nil {
		return nil, err
	}
	runs := make(map[worktree.ID]Run, len(rows))
	for _, row := range rows {
		r := fromRow(row)
		runs[r.WorktreeID] = r
	}
	return runs, nil
}

// LatestInPane is the newest run recorded in a setup window's pane, the
// highest seq (the run status shows), or nil.
func LatestInPane(st *sqlite.Store, paneID pane.ID) (*Run, error) {
	row, err := db.New(st.DB).LatestRunInPane(background, sqlite.Value(string(paneID)))
	return runOrNil(row, err)
}

// runOrNil reads a run's row, or gives nil when the query found none.
func runOrNil(row db.SetupRun, err error) (*Run, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r := fromRow(row)
	return &r, nil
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

// Failed reports whether setup needs you: a command failed, or the run
// ended without finishing (Died).
func (s State) Failed() bool { return s == Failed || s == Died }

// Probe is what's read to say where a worktree's setup stands.
type Probe struct {
	Latest, LastSuccess *Run
	Locked              bool              // a process holds the setup lock; read only when Latest isn't finished
	Hashes              map[string]string // the lockfiles' hashes now; read only when LastSuccess != nil
}

// StateFrom is where setup stands: NotRun with no run; Succeeded or Failed
// once finished; Running while locked or its window is open; else Died.
// A run that never finished is Running while something still runs it: its
// setup window (windowOpen, which also covers the moment before the
// window's process starts) or a process holding Lock. Otherwise it Died,
// with tmux or the machine.
func StateFrom(latest *Run, locked, windowOpen bool) State {
	switch {
	case latest == nil:
		return NotRun
	case latest.Succeeded():
		return Succeeded
	case latest.Finished():
		return Failed
	case locked || windowOpen:
		return Running
	}
	return Died
}

// StateOf is where a worktree's latest setup stands, and that run (nil
// when NotRun), by StateFrom. It takes the lock and asks windowOpen only
// for a run that isn't finished, and asks windowOpen only when no process
// holds the lock.
func StateOf(st *sqlite.Store, worktreeID worktree.ID, windowOpen func() bool) (State, *Run) {
	r, err := Latest(st, worktreeID)
	if err != nil || r == nil {
		return NotRun, nil
	}
	locked, open := false, false
	if !r.Finished() {
		locked = Locked(st, worktreeID)
		open = !locked && windowOpen()
	}
	return StateFrom(r, locked, open), r
}

// NeedsRerun reports whether the latest run failed or died, leaving the
// setup window to the caller. A worktree with no runs doesn't: imported
// ones were set up by the old hooks. It ignores staleness: resume and
// restore rerun only what failed.
func NeedsRerun(st *sqlite.Store, worktreeID worktree.ID) bool {
	s, _ := StateOf(st, worktreeID, func() bool { return false })
	return s.Failed()
}

// WantsRerun reports whether you'd rerun a worktree's setup: it failed,
// died or went stale, and isn't running.
func WantsRerun(s State, stale bool) bool {
	return s != Running && (s.Failed() || stale)
}

// WindowName is the window a worktree's setup runs in: "<repo>:setup" in
// a task, so each repo's runs side by side, and "setup" for a record from
// the old layout, whose session may still be running from before migrate.
func WindowName(repoName string, inTask bool) string {
	return pane.SetupWindowName(repoName, inTask)
}

// ErrRunning is Lock's answer when setup is already running.
var ErrRunning = errs.New(errs.Conflict, "setup is already running")

// Lock marks a worktree's setup as running until release is called or
// the process exits (the kernel drops the lock with it), so a second wisp
// setup can't start beside it, and StateOf can tell a run still going
// from one that died. Whoever runs the commands holds it: wisp setup in a
// terminal holds it by its path (LockFile), which wispd gives it, through
// Hold.
func Lock(st *sqlite.Store, worktreeID worktree.ID) (release func(), err error) {
	return Hold(LockFile(st, worktreeID))
}

// Hold takes the setup lock in the file at path, a worktree's LockFile,
// as Lock does: ErrRunning when another process holds it.
func Hold(path string) (release func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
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

// Locked reports whether a process holds the worktree's setup lock. A lock
// that can't be opened counts as not held.
func Locked(st *sqlite.Store, worktreeID worktree.ID) bool {
	release, err := Lock(st, worktreeID)
	if err != nil {
		return errors.Is(err, ErrRunning)
	}
	release()
	return false
}

// LockFile is the file a worktree's setup lock is held in (Lock), in
// LogDir. It is named by the worktree's display id, which is the id a
// build from before qids named it by, so a setup running across an
// upgrade keeps its lock. An id that isn't a qid has no display id and
// names it itself.
func LockFile(st *sqlite.Store, worktreeID worktree.ID) string {
	name := worktreeID.DisplayID()
	if name == "" {
		name = string(worktreeID)
	}
	return filepath.Join(LogDir(st), "setup-"+name+".lock")
}

// StaleFrom reports whether a lockfile changed since the last success:
// one changed, appeared or went. With no success it isn't stale.
func StaleFrom(lastSuccess *Run, hashesNow map[string]string) bool {
	if lastSuccess == nil {
		return false
	}
	if len(hashesNow) != len(lastSuccess.LockfileHashes) {
		return true
	}
	for k, v := range hashesNow {
		if lastSuccess.LockfileHashes[k] != v {
			return true
		}
	}
	return false
}

// Get reads the run with this id.
func Get(st *sqlite.Store, id ID) (*Run, error) { return GetIn(st.DB, id) }

// GetIn is Get in the caller's transaction.
func GetIn(q sqlite.DBTX, id ID) (*Run, error) {
	row, err := db.New(q).GetRun(background, string(id))
	if err != nil {
		return nil, fmt.Errorf("setup run %s: %w", id.DisplayID(), err)
	}
	r := fromRow(row)
	return &r, nil
}

// ByDisplayID is the id of the run with this display id, "" when none has
// it.
func ByDisplayID(q sqlite.Tx, displayID string) (ID, error) {
	id, err := db.New(q).RunIDByDisplayID(background, displayID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return ID(id), err
}

// Prune keeps the last Keep runs of a worktree and deletes older logs:
// wispd prunes once a run's end is recorded.
func Prune(st *sqlite.Store, worktreeID worktree.ID) error {
	q := db.New(st.DB)
	olds, err := q.RunsPastKeep(background, db.RunsPastKeepParams{WorktreeID: string(worktreeID), Keep: Keep})
	if err != nil {
		return err
	}
	for _, o := range olds {
		if err := q.DeleteRun(background, o.ID); err != nil {
			return err
		}
		os.Remove(o.LogPath)
	}
	return nil
}

// RemoveLogs deletes the logs of all a worktree's runs, for wisp remove
// (which deletes the rows through DeleteRunsFor).
func RemoveLogs(st *sqlite.Store, worktreeID worktree.ID) error {
	files, err := LogFiles(st, worktreeID)
	if err != nil {
		return err
	}
	for _, f := range files {
		os.Remove(f)
	}
	return nil
}

// LogFiles names the files of a worktree's setup that go with it: each of
// its runs' logs, then its setup lock file. Read them while its runs are
// recorded.
func LogFiles(st *sqlite.Store, worktreeID worktree.ID) ([]string, error) {
	paths, err := db.New(st.DB).LogPathsOf(background, string(worktreeID))
	if err != nil {
		return nil, err
	}
	return append(paths, LockFile(st, worktreeID)), nil
}
