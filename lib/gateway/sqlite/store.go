// Package sqlite opens wisp.db: connection settings, migrations, backups and
// the damaged-database message.
//
// wispd is the only wisp process that opens the database: with
// OpenCurrent, which never migrates and refuses a database behind this
// build, then, when it is behind, with Open, which migrates it. wisp db
// restore, with wispd down, puts a backup back with Restore. Open, OpenCurrent and Check give the
// damaged-database message with its recovery steps, and Explain turns a
// later statement's damage error into it. The settings, the migration
// history check and the damaged-database message follow T3 Code's SQLite
// setup (see the wisp-next ERD).
//
// schema.sql is the schema the migrations in schema.go build, written out for
// sqlc. TestSchemaFileIsCurrent keeps it current: after a migration, run
// go test ./lib/gateway/sqlite -run TestSchemaFileIsCurrent -update.
//
// The domains' SQL runs through sqlc. This package's own SQL stays hand-written:
// the migration runner, backups and log moves.
//
// Unavailable sorts a write's error: one that fails every write (busy,
// locked, damaged, closed, or the caller gave up) or one that belongs to
// what was written. wispd's spool replay keeps a batch on the first kind.
package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"wisp/lib/common/errs"
	"wisp/lib/common/timefmt"
)

// DBTX is what sqlc's generated code runs through. *sql.DB and *sql.Tx are
// both one.
type DBTX interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	PrepareContext(context.Context, string) (*sql.Stmt, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Execer is what a write runs through: the database, or a transaction the
// write belongs to.
type Execer interface {
	DBTX
	Exec(query string, args ...any) (sql.Result, error)
}

// Tx is what a write that reads first runs through: a transaction that
// several domains' writes share, or the database. *sql.Tx and *sql.DB are
// both one.
type Tx interface {
	Execer
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

var (
	_ Tx = (*sql.DB)(nil)
	_ Tx = (*sql.Tx)(nil)
)

// Store is an open wisp.db.
type Store struct {
	DB   *sql.DB
	Path string
}

// DefaultPath is $XDG_STATE_HOME/wisp/wisp.db, or ~/.local/state/wisp/wisp.db.
func DefaultPath() string { return filepath.Join(stateBase(), "wisp", "wisp.db") }

// LegacyDir is the state folder from before ws was renamed wisp.
func LegacyDir() string { return filepath.Join(stateBase(), "ws") }

func stateBase() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "state")
	}
	return base
}

// Open opens (creating if needed) the database at path, applies the
// connection settings and runs any pending migrations. Before migrating a
// database that has any, it keeps a copy as it was in the backups folder,
// for a rollback to the build before.
func Open(path string) (*Store, error) {
	if err := forbidden(); err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// The folder also holds backups and logs; keep it private even if it
	// already existed with a wider mode.
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	// Create the file ourselves so it, and the -wal and -shm files SQLite
	// derives from it, are 0600 from the start.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, err
	}
	st := &Store{DB: db, Path: path}
	if err := st.migrate(); err != nil {
		db.Close()
		if isDamaged(err) {
			return nil, damagedError(path)
		}
		return nil, err
	}
	return st, nil
}

// OpenCurrent opens the database at path without migrating: a database
// behind this build fails with code conflict, "wisp.db is at schema <n>;
// this wisp needs <m>: wisp daemon status" (a *BehindError); one ahead fails
// as Open does. A missing database is at schema 0, and OpenCurrent doesn't
// make one. It writes nothing.
func OpenCurrent(path string) (*Store, error) {
	if err := forbidden(); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, &BehindError{Path: path, At: 0, Needs: Schema()}
	} else if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", currentDSN(path))
	if err != nil {
		return nil, err
	}
	st := &Store{DB: db, Path: path}
	if err := st.current(); err != nil {
		db.Close()
		if isDamaged(err) {
			return nil, damagedError(path)
		}
		return nil, err
	}
	return st, nil
}

// BehindError is OpenCurrent's error for a database behind this build.
type BehindError struct {
	Path      string
	At, Needs int // the newest migration the database has, and this build's
}

func (e *BehindError) Error() string {
	return fmt.Sprintf("%s is at schema %d; this wisp needs %d: wisp daemon status", filepath.Base(e.Path), e.At, e.Needs)
}

// ErrCode makes a BehindError a conflict.
func (e *BehindError) ErrCode() errs.Code { return errs.Conflict }

// Schema is the newest migration this build has.
func Schema() int { return migrations[len(migrations)-1].id }

// current checks, reading only, that the database has every migration this
// build has and none it doesn't.
func (s *Store) current() error {
	// A read-only transaction is a deferred BEGIN, despite _txlock=immediate:
	// it never waits for another wisp's write lock.
	tx, err := s.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // it only reads
	table, err := runnerTable(tx)
	if err != nil {
		return err
	}
	applied := map[int]string{}
	if table != "" {
		if applied, err = recorded(tx, table); err != nil {
			return err
		}
	}
	if err := s.checkHistory(applied); err != nil {
		return err
	}
	at := 0
	for id := range applied {
		at = max(at, id)
	}
	for _, m := range migrations {
		if _, ok := applied[m.id]; !ok {
			return &BehindError{Path: s.Path, At: at, Needs: Schema()}
		}
	}
	return nil
}

// Check reads the whole database (PRAGMA quick_check) and reports damage
// with the recovery steps. Open reads only a few pages; damage elsewhere
// would surface later as a bare SQLite error from whatever ran into it.
func (s *Store) Check() error {
	// quick_check reports damage in rows, or fails outright on a page it
	// can't read at all.
	var first string
	err := s.DB.QueryRow("PRAGMA quick_check(1)").Scan(&first)
	switch {
	case err != nil && isDamaged(err):
		return damagedError(s.Path)
	case err != nil:
		return err
	case first != "ok":
		return damagedError(s.Path)
	}
	return nil
}

// Explain is err, or, when err is SQLite finding the database damaged
// (SQLITE_CORRUPT or SQLITE_NOTADB) anywhere in its chain, the
// damaged-database error with the recovery steps, as Open and Check give
// it. wispd answers a read that ran into damage with it.
func (s *Store) Explain(err error) error {
	if err != nil && isDamaged(err) {
		return damagedError(s.Path)
	}
	return err
}

// Close closes the database.
func (s *Store) Close() error { return s.DB.Close() }

func dsn(path string) string { return dsnOf(path, true) }

// currentDSN is dsn without switching the database to WAL, which writes
// its header: OpenCurrent writes nothing to a database it refuses. One
// that's current is in WAL mode already, from wispd's Open. Its mode=rw
// opens the file read-write but never creates it.
func currentDSN(path string) string { return dsnOf(path, false) }

func dsnOf(path string, setWAL bool) string {
	pragmas := []string{
		// Hooks from ~20 agents write from separate processes; wait
		// rather than fail with SQLITE_BUSY. First, so the rest wait too.
		"busy_timeout(5000)",
	}
	if setWAL {
		pragmas = append(pragmas, "journal_mode(WAL)")
	}
	pragmas = append(pragmas,
		// App crashes lose nothing; an OS crash can roll back commits
		// after the last checkpoint, without corruption.
		"synchronous(NORMAL)",
		// macOS fsync misses drive caches; this flushes them at checkpoints.
		"checkpoint_fullfsync(1)",
		"foreign_keys(1)",
		"temp_store(MEMORY)",
		"journal_size_limit(67108864)",
	)
	q := "_txlock=immediate"
	if !setWAL {
		q = "mode=rw&" + q
	}
	for _, p := range pragmas {
		q += "&_pragma=" + p
	}
	return fileURI(path, q)
}

// fileURI is a file: URI for the database at path, with query. The path is
// escaped: a # or ? in it would end it, and a % would start an escape.
func fileURI(path, query string) string {
	u := url.URL{Scheme: "file", Path: path, RawQuery: query}
	return u.String()
}

// isDamaged reports SQLITE_CORRUPT (11) and SQLITE_NOTADB (26).
func isDamaged(err error) bool {
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		switch coded.Code() & 0xff {
		case 11, 26:
			return true
		}
	}
	return false
}

// Unavailable reports whether err fails every write, not just the one
// that met it: the store is busy past its timeout, locked, damaged, can't
// be opened, read or written, or closed, or the caller gave up. A caller
// applying a batch keeps it for later on such an error.
func Unavailable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, sql.ErrConnDone) {
		return true
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		switch coded.Code() & 0xff {
		case 5, 6, 8, 10, 11, 13, 14, 26: // busy, locked, readonly, ioerr, corrupt, full, cantopen, notadb
			return true
		}
	}
	// database/sql's own error for a closed *sql.DB isn't exported.
	return strings.Contains(err.Error(), "sql: database is closed")
}

func damagedError(path string) error {
	return fmt.Errorf("the wisp database at %s is damaged or is not a SQLite database. "+
		"To recover, run `wisp daemon uninstall` so wispd lets go of it, "+
		"move %s and the %s-wal and %s-shm files next to it out of the folder, "+
		"run `wisp db restore` to put back the newest backup, "+
		"then run `wisp install-hooks` to start wispd again. Nothing else was touched",
		path, filepath.Base(path), filepath.Base(path), filepath.Base(path))
}

// Stamp is how a time is stored in the database.
func Stamp(t time.Time) string { return timefmt.Stamp(t) }

// Now is the current time as stored in the database.
func Now() string { return Stamp(time.Now()) }

type migration struct {
	id   int
	name string
	sql  string
}

func (s *Store) migrate() error {
	applied, err := s.history()
	if err != nil {
		return err
	}
	if err := s.checkHistory(applied); err != nil {
		return err
	}
	var pending []migration
	for _, m := range migrations {
		if _, ok := applied[m.id]; !ok {
			pending = append(pending, m)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	// A new database has nothing to keep.
	before := ""
	if len(applied) > 0 {
		if before, err = s.backupBefore(pending[len(pending)-1].id); err != nil {
			return fmt.Errorf("backing up before migrating: %w", err)
		}
	}
	for _, m := range pending {
		if err := s.apply(m); err != nil {
			if before != "" {
				return fmt.Errorf("migration %d_%s: %w. The database as it was before migrating is kept at %s",
					m.id, m.name, err, before)
			}
			return fmt.Errorf("migration %d_%s: %w", m.id, m.name, err)
		}
	}
	return nil
}

// history reads the recorded migrations from the runner's table: migration,
// or migrations, its name before every table became singular, on a
// database no migration has renamed it in yet. A new database gets an
// empty migration table. It reads in one transaction, so another process
// renaming the table meanwhile can't make it read the tripwire migration 9
// leaves under the old name.
func (s *Store) history() (map[int]string, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }() // read-only unless it creates the table
	table, err := runnerTable(tx)
	if err != nil {
		return nil, err
	}
	if table == "" {
		if _, err := tx.Exec(`CREATE TABLE migration (
			id         INTEGER PRIMARY KEY,
			name       TEXT NOT NULL,
			applied_at TEXT NOT NULL
		)`); err != nil {
			return nil, err
		}
		return map[int]string{}, tx.Commit()
	}
	return recorded(tx, table)
}

// recorded reads the migrations recorded in the runner's table.
func recorded(tx Tx, table string) (map[int]string, error) {
	rows, err := tx.Query("SELECT id, name FROM " + table + " ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	applied := map[int]string{}
	for rows.Next() {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		applied[id] = name
	}
	return applied, rows.Err()
}

// runnerTable is the name of the runner's table: migration, else
// migrations, else "" when there's none yet.
func runnerTable(q Tx) (string, error) {
	var old, current int
	if err := q.QueryRow(`SELECT
		COALESCE(SUM(name = 'migrations'), 0), COALESCE(SUM(name = 'migration'), 0)
		FROM sqlite_master WHERE type = 'table'`).Scan(&old, &current); err != nil {
		return "", err
	}
	switch {
	case current > 0:
		return "migration", nil
	case old > 0:
		return "migrations", nil
	}
	return "", nil
}

// checkHistory refuses a database whose recorded migrations differ from
// this build's list, or that holds migrations this build doesn't know.
func (s *Store) checkHistory(applied map[int]string) error {
	known := map[int]string{}
	for _, m := range migrations {
		known[m.id] = m.name
	}
	ids := make([]int, 0, len(applied))
	for id := range applied {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	var problems []string
	for _, id := range ids {
		name := applied[id]
		want, ok := known[id]
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("%d_%s (unknown to this build)", id, name))
		case want != name:
			problems = append(problems, fmt.Sprintf("%d_%s (this build: %d_%s)", id, name, id, want))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("the wisp database at %s was written by a different wisp build: %s. "+
			"Use the wisp build that wrote it, or restore a backup with `wisp db restore`; nothing was changed",
			s.Path, strings.Join(problems, ", "))
	}
	return nil
}

// apply runs one migration in its own transaction, unless another process
// already recorded it. It runs with foreign keys off, as SQLite's procedure
// for changing a table asks: dropping a table that others reference then
// deletes nothing through their ON DELETE actions. Before it commits,
// foreign_key_check must find no broken reference that wasn't broken
// before it ran.
//
// On a database whose runner table is still called migrations, the first
// migration renames it in the same transaction, so the history moves only
// with the migration that needs the new name.
func (s *Store) apply(m migration) error {
	ctx := context.Background()
	// The pragma is per connection and can't change inside a transaction,
	// so the migration holds one connection from before it begins.
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return err
	}
	defer func() {
		// A connection with foreign keys off mustn't go back to the pool.
		var on int
		_, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = ON")
		if err == nil {
			err = conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&on)
		}
		if err != nil || on != 1 {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()

	tx, err := conn.BeginTx(ctx, nil) // BEGIN IMMEDIATE, from _txlock
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	table, err := runnerTable(tx)
	if err != nil {
		return err
	}
	if table == "migrations" {
		if _, err := tx.Exec("ALTER TABLE migrations RENAME TO migration"); err != nil {
			return err
		}
	}
	var done int
	if err := tx.QueryRow("SELECT COUNT(*) FROM migration WHERE id = ?", m.id).Scan(&done); err != nil {
		return err
	}
	if done > 0 {
		return nil
	}
	broken, err := brokenReferences(tx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(m.sql); err != nil {
		return err
	}
	if err := checkForeignKeys(tx, broken); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO migration (id, name, applied_at) VALUES (?, ?, ?)", m.id, m.name, Now()); err != nil {
		return err
	}
	return tx.Commit()
}

// reference is a row foreign_key_check reports: a row of table whose
// reference to parent (its foreign key fk) is broken.
type reference struct {
	table  string
	rowid  int64
	parent string
	fk     int
}

// brokenReferences lists every broken reference in the database.
func brokenReferences(tx *sql.Tx) (map[reference]bool, error) {
	rows, err := tx.Query("PRAGMA foreign_key_check")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[reference]bool{}
	for rows.Next() {
		var r reference
		var rowid sql.NullInt64
		if err := rows.Scan(&r.table, &rowid, &r.parent, &r.fk); err != nil {
			return nil, err
		}
		r.rowid = rowid.Int64
		out[r] = true
	}
	return out, rows.Err()
}

// checkForeignKeys fails on the first broken reference that isn't one of
// before, the ones broken before the migration ran.
func checkForeignKeys(tx *sql.Tx, before map[reference]bool) error {
	after, err := brokenReferences(tx)
	if err != nil {
		return err
	}
	var found []reference
	for r := range after {
		if !before[r] {
			found = append(found, r)
		}
	}
	if len(found) == 0 {
		return nil
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].table != found[j].table {
			return found[i].table < found[j].table
		}
		return found[i].rowid < found[j].rowid
	})
	r := found[0]
	msg := fmt.Sprintf("it would leave row %d of %s referring to a missing %s row", r.rowid, r.table, r.parent)
	if n := len(before); n > 0 {
		msg += fmt.Sprintf(" (the database already had %d broken %s before it, which it leaves as they are)",
			n, plural(n, "reference", "references"))
	}
	return errors.New(msg + "; nothing was changed")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// NewerSchema reports that a newer wisp has migrated the database since this
// one opened it; a long-running wisp (the picker) then replaces itself.
func (s *Store) NewerSchema() bool {
	var latest int
	if err := s.DB.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM migration`).Scan(&latest); err != nil {
		return false
	}
	return latest > Schema()
}
