// Package compose builds what wispd serves from: the store, opened and
// migrated, config.toml, each domain's section, and the composer and the
// process and tmux lookups its reads use.
package compose

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"

	"wisp/config"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Config is each domain's section of config.toml, decoded as the root
// config package decodes them.
type Config = config.Sections

// LoadConfig reads config.toml at path, with home for ~, through the root
// config package's decoder. Its warnings go to logf, a line each.
func LoadConfig(path, home string, logf func(string, ...any)) (Config, error) {
	var warnings bytes.Buffer
	cfg, err := config.Decode(path, home, &warnings)
	if err != nil {
		return Config{}, err
	}
	for _, line := range strings.Split(strings.TrimSuffix(warnings.String(), "\n"), "\n") {
		if line != "" {
			logf("%s", line)
		}
	}
	return cfg, nil
}

// Open opens the store at path, migrating, and checks it (quick_check).
// A migration is logged before it runs: it can outlast a command's wait,
// and the command shows the log's tail.
func Open(path string, logf func(string, ...any)) (*sqlite.Store, error) {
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

// Composer is the composer wispd keeps for its life, so its caches last:
// over st, with the tasks' folders in cfg's tasks folder. A tmux error
// reads as nothing running, as it does for wisp list.
func Composer(st *sqlite.Store, cfg Config) *view.Composer {
	return view.New(st, cfg.Task.TasksDir)
}

// OwnerAlive reports whether a run's owner still runs: its pid, started
// when the run says (process.Alive). A run with no owner has none.
func OwnerAlive(o run.Owner) (bool, error) { return process.Alive(o.PID, o.Started) }

// PaneSession is the tmux session pane is in, "" for no pane or one tmux
// doesn't know. It asks tmux for the session's name only: wispd never
// reads wisp's tmux tags (@ws_session, @ws_pane).
func PaneSession(pane string) string {
	if pane == "" {
		return ""
	}
	s, err := tmux.DisplayMessage(pane, "#{session_name}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}
