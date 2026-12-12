// Package compose builds what wispd serves from: the store, opened and
// migrated, and config.toml, each domain's section.
package compose

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"

	"wisp/config"
	"wisp/lib/gateway/sqlite"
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
