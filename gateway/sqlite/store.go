// Package sqlite opens wisp.db: connection settings, migrations, backups and
// the damaged-database message.
//
// Every wisp process opens the database itself; there is no server. The
// settings, the migration history check and the damaged-database message
// follow T3 Code's SQLite setup (see the wisp-next ERD).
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
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"wisp/common/timefmt"
)

// Execer is what a write runs through: the database, or a transaction the
// write belongs to.
type Execer interface {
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
// connection settings and runs any pending migrations.
func Open(path string) (*Store, error) {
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

// Close closes the database.
func (s *Store) Close() error { return s.DB.Close() }

func dsn(path string) string {
	pragmas := []string{
		// Hooks from ~20 agents write from separate processes; wait
		// rather than fail with SQLITE_BUSY. First, so the rest wait too.
		"busy_timeout(5000)",
		"journal_mode(WAL)",
		// App crashes lose nothing; an OS crash can roll back commits
		// after the last checkpoint, without corruption.
		"synchronous(NORMAL)",
		// macOS fsync misses drive caches; this flushes them at checkpoints.
		"checkpoint_fullfsync(1)",
		"foreign_keys(1)",
		"temp_store(MEMORY)",
		"journal_size_limit(67108864)",
	}
	q := "_txlock=immediate"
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

func damagedError(path string) error {
	return fmt.Errorf("the wisp database at %s is damaged or is not a SQLite database. "+
		"To recover, move %s and the %s-wal and %s-shm files next to it out of the folder, "+
		"then run `wisp db restore` to put back the newest backup. Nothing else was touched",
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
	if err := s.renameRunnerTable(); err != nil {
		return err
	}
	if _, err := s.DB.Exec(`CREATE TABLE IF NOT EXISTS migration (
		id         INTEGER PRIMARY KEY,
		name       TEXT NOT NULL,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return err
	}
	if err := s.checkHistory(); err != nil {
		return err
	}
	for _, m := range migrations {
		if err := s.apply(m); err != nil {
			return fmt.Errorf("migration %d_%s: %w", m.id, m.name, err)
		}
	}
	return nil
}

// renameRunnerTable keeps the history of a database whose runner table is
// still called migrations, the name it had before every table became singular.
func (s *Store) renameRunnerTable() error {
	var old, current int
	if err := s.DB.QueryRow(`SELECT
		COALESCE(SUM(name = 'migrations'), 0), COALESCE(SUM(name = 'migration'), 0)
		FROM sqlite_master WHERE type = 'table'`).Scan(&old, &current); err != nil {
		return err
	}
	if old == 0 || current > 0 {
		return nil
	}
	if _, err := s.DB.Exec("ALTER TABLE migrations RENAME TO migration"); err != nil {
		// Another process may have renamed it first.
		if tableCount(s.DB, "migration") > 0 {
			return nil
		}
		return err
	}
	return nil
}

func tableCount(db *sql.DB, name string) int {
	var n int
	_ = db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&n)
	return n
}

// checkHistory refuses a database whose recorded migrations differ from
// this build's list, or that holds migrations this build doesn't know.
func (s *Store) checkHistory() error {
	rows, err := s.DB.Query("SELECT id, name FROM migration ORDER BY id")
	if err != nil {
		return err
	}
	defer rows.Close()
	known := map[int]string{}
	for _, m := range migrations {
		known[m.id] = m.name
	}
	var problems []string
	for rows.Next() {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		want, ok := known[id]
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("%d_%s (unknown to this build)", id, name))
		case want != name:
			problems = append(problems, fmt.Sprintf("%d_%s (this build: %d_%s)", id, name, id, want))
		}
	}
	if err := rows.Err(); err != nil {
		return err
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
// foreign_key_check must find every reference intact.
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
		if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
			// A connection with foreign keys off mustn't go back to the pool.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()

	tx, err := conn.BeginTx(ctx, nil) // BEGIN IMMEDIATE, from _txlock
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	var done int
	if err := tx.QueryRow("SELECT COUNT(*) FROM migration WHERE id = ?", m.id).Scan(&done); err != nil {
		return err
	}
	if done > 0 {
		return nil
	}
	if _, err := tx.Exec(m.sql); err != nil {
		return err
	}
	if err := checkForeignKeys(tx); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO migration (id, name, applied_at) VALUES (?, ?, ?)", m.id, m.name, Now()); err != nil {
		return err
	}
	return tx.Commit()
}

// checkForeignKeys fails on the first row whose reference
// foreign_key_check finds broken.
func checkForeignKeys(tx *sql.Tx) error {
	rows, err := tx.Query("PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var fk int
		if err := rows.Scan(&table, &rowid, &parent, &fk); err != nil {
			return err
		}
		return fmt.Errorf("it would leave row %d of %s referring to a missing %s row; nothing was changed",
			rowid.Int64, table, parent)
	}
	return rows.Err()
}

// NewerSchema reports that a newer wisp has migrated the database since this
// one opened it; a long-running wisp (the picker) then replaces itself.
func (s *Store) NewerSchema() bool {
	var latest int
	if err := s.DB.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM migration`).Scan(&latest); err != nil {
		return false
	}
	return latest > migrations[len(migrations)-1].id
}
