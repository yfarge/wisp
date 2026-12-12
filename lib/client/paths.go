package client

import (
	"fmt"
	"os"
	"path/filepath"
)

// MaxSocketPath is the longest socket path that fits in a sockaddr_un on macOS (104 bytes with the NUL).
const MaxSocketPath = 103

// Paths are the files wispd keeps: DB is wisp.db, which wispd opens and
// migrates.
type Paths struct{ Dir, Socket, Lock, Spool, Log, DB string }

// DefaultPaths puts them in $XDG_STATE_HOME/wisp, or ~/.local/state/wisp when that is unset.
// It fails when neither is set and the home folder can't be found.
func DefaultPaths() (Paths, error) {
	if state := os.Getenv("XDG_STATE_HOME"); state != "" {
		return PathsIn(filepath.Join(state, "wisp")), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("find wispd's state folder: %w", err)
	}
	return PathsIn(filepath.Join(home, ".local", "state", "wisp")), nil
}

// PathsIn puts them in dir.
func PathsIn(dir string) Paths {
	return Paths{
		Dir:    dir,
		Socket: filepath.Join(dir, "wispd.sock"),
		Lock:   filepath.Join(dir, "wispd.lock"),
		Spool:  filepath.Join(dir, "spool"),
		Log:    filepath.Join(dir, "logs", "wispd.log"),
		DB:     filepath.Join(dir, "wisp.db"),
	}
}

// Check reports an error naming the socket path and its length when the path is too long to listen on.
func (p Paths) Check() error {
	if n := len(p.Socket); n > MaxSocketPath {
		return fmt.Errorf("socket path %s is %d bytes; the limit is %d. Set XDG_STATE_HOME to a shorter folder", p.Socket, n, MaxSocketPath)
	}
	return nil
}
