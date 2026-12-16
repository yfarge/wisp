// Package compose builds what wispd serves from: the store, opened and
// migrated, config.toml, each domain's section, and the composer and the
// process and tmux lookups its reads use.
package compose

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"wisp/apps/wispd/internal/config"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Config is each domain's section of config.toml, decoded as the root
// config package decodes them.
type Config = config.Sections

// Shared is the config wispd's chores, its reads and its composer use:
// the one it read as it started, then each config.toml its config chore
// read again that decoded (F12). A command reads config.toml per request
// instead (ReadConfig).
type Shared struct {
	mu  sync.RWMutex
	cfg Config
}

// NewShared is a Shared holding cfg.
func NewShared(cfg Config) *Shared { return &Shared{cfg: cfg} }

// Get is the config in force.
func (s *Shared) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// Set puts cfg in force.
func (s *Shared) Set(cfg Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
}

// LoadConfig reads config.toml at path, with home for ~, through the root
// config package's decoder (ReadConfig). Its warnings go to logf, a line
// each.
func LoadConfig(path, home string, logf func(string, ...any)) (Config, error) {
	cfg, warnings, err := ReadConfig(path, home)
	for _, line := range warnings {
		logf("%s", line)
	}
	return cfg, err
}

// ReadConfig reads config.toml at path, with home for ~, through the root
// config package's decoder, and gives its warnings, a line each, for a
// command to say, as wisp's commands always have.
func ReadConfig(path, home string) (Config, []string, error) {
	var buf bytes.Buffer
	cfg, err := config.Decode(path, home, &buf)
	if err != nil {
		return Config{}, nil, err
	}
	var warnings []string
	for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		if line != "" {
			warnings = append(warnings, line)
		}
	}
	return cfg, warnings, nil
}

// Open opens the store at path, migrating, and checks it (quick_check).
// A migration is logged before it runs: it can outlast a command's wait,
// and the command shows the log's tail. With no file at path it makes the
// store, unless the backups folder beside it holds copies: then the file
// was moved aside (the damaged-database steps), and an empty store in its
// place would take hook writes before wisp db restore puts a backup back.
func Open(path string, logf func(string, ...any)) (*sqlite.Store, error) {
	if err := refuseNewBesideBackups(path); err != nil {
		return nil, err
	}
	st, err := sqlite.OpenCurrent(path)
	var behind *sqlite.BehindError
	switch {
	case errors.As(err, &behind):
		logf("wispd: migrating %s to %d", filepath.Base(path), behind.Needs)
		if st, err = sqlite.Open(path); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	}
	if err := st.Check(); err != nil {
		st.Close()
		return nil, err
	}
	return st, nil
}

// refuseNewBesideBackups fails when there's no file at path but its
// backups folder holds copies of it.
func refuseNewBesideBackups(path string) error {
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return nil // there, or Open says what's wrong
	}
	copies, err := sqlite.Backups(path)
	if err != nil {
		return fmt.Errorf("list the backups beside %s: %w", path, err)
	}
	if len(copies) == 0 {
		return nil // a first start
	}
	return fmt.Errorf("%s is missing, but %s holds backups of it, so wispd won't make an empty one in its place. "+
		"To put the newest backup back, run `wisp daemon uninstall`, then `wisp db restore`, then `wisp install-hooks`. "+
		"To start with an empty database, move %s aside",
		path, sqlite.BackupDir(path), sqlite.BackupDir(path))
}

// Composer is the composer wispd keeps for its life, so its caches last:
// over st, with the tasks' folders in the tasks folder of cfg as it is in
// force at each read. A tmux error
// reads as nothing running, as it does for wisp list, and goes to logf
// once for each change of its text: a lasting one isn't logged on every
// read.
func Composer(st *sqlite.Store, cfg *Shared, logf func(string, ...any)) *view.Composer {
	c := view.Following(st, func() string { return cfg.Get().Task.TasksDir })
	var mu sync.Mutex
	last := ""
	c.Report = func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if msg := err.Error(); msg != last {
			last = msg
			logf("tmux failed; tasks read as not running: %s", msg)
		}
	}
	return c
}

// OwnerAlive reports whether a run's owner still runs: its pid, started
// when the run says (process.Alive). A run with no owner has none.
func OwnerAlive(o run.Owner) (bool, error) { return process.Alive(o.PID, o.Started) }

// PaneSession is the tmux session pane is in, when socket is the server
// wispd's tmux talks to: pane ids repeat across servers. It is "" for no
// pane, a pane of another server, or one tmux doesn't know. It asks tmux
// for the server's socket and the session's name only: wispd never reads
// wisp's tmux tags (@ws_session, @ws_pane).
func PaneSession(socket, pane string) string {
	if socket == "" || pane == "" {
		return ""
	}
	out, err := tmux.DisplayMessage(pane, "#{socket_path}\t#{session_name}")
	if err != nil {
		return ""
	}
	theirs, session, ok := strings.Cut(strings.TrimSpace(out), "\t")
	if !ok || theirs != socket {
		return ""
	}
	return session
}
