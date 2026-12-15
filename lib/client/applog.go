package client

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LogFile is the app log name in logs/, beside wispd's own log: hook.log,
// which the hooks, the picker and Tab completion write, or purge.log.
func (p Paths) LogFile(name string) string { return filepath.Join(p.Dir, "logs", name) }

// DefaultLogFile is the app log name in logs/ in the default state folder
// (DefaultPaths), for an app with no Paths at hand. With no XDG_STATE_HOME
// and no home folder, the folder is relative, as the store's is.
func DefaultLogFile(name string) string {
	p, err := DefaultPaths()
	if err != nil {
		p = PathsIn(filepath.Join(".local", "state", "wisp"))
	}
	return p.LogFile(name)
}

// AppLog adds a line to the log at path, stamped with the time, and more
// (a stack) under it. It can't fail its caller: a log it can't write is
// dropped.
func AppLog(path, line, more string) {
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), line)
	if more = strings.TrimSpace(more); more != "" {
		fmt.Fprintf(f, "%s\n", more)
	}
}
