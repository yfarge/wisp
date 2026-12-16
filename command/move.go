package command

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/gateway/sqlite"
)

// MoveFromWs moves ws's folders to wisp's, once, on wisp's first run:
// ~/.config/ws to ~/.config/wisp and the state folder to wisp's.
//
// When the state can't be moved, going on would open a new, empty database
// in place of the old one, so it returns an error and wisp stops. main.go
// stops a background command (a hook, the status line) quietly instead: it
// runs all the time, and an error from each one would get in the agents'
// way. background also keeps its warnings quiet. The next command you run
// tries the move again and says what's wrong.
func MoveFromWs(background bool) error {
	warn := func(format string, args ...any) {
		if !background {
			fmt.Fprintf(os.Stderr, "wisp: warning: "+format+"\n", args...)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	oldCfg, newCfg := filepath.Join(home, ".config", "ws"), filepath.Join(home, ".config", "wisp")
	if _, err := os.Stat(oldCfg); err == nil {
		if err := moveDir(oldCfg, newCfg, "~/.config/ws", "~/.config/wisp"); err != nil {
			warn("moving %s to %s: %v", oldCfg, newCfg, err)
		}
	}
	oldState, newState := sqlite.LegacyDir(), filepath.Dir(sqlite.DefaultPath())
	if _, err := os.Stat(oldState); err != nil {
		return nil
	}
	damaged, err := sqlite.MoveState(oldState, newState)
	switch {
	case err != nil && exists(newState):
		warn("moved ws's state to %s, but couldn't delete %s, which holds only ws's old database: %v", newState, oldState, err)
	case err != nil:
		return errs.New(errs.Internal, "couldn't move ws's state from %s to %s: %w\nNothing was deleted; what has moved so far is in %s.moving. Fix that and run wisp again: it carries on with the move.", oldState, newState, err, newState)
	case damaged:
		warn("ws's database was damaged; it was moved as it is to %s", sqlite.DefaultPath())
	}
	return nil
}

// exists reports whether p is there.
func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// moveDir moves the config folder from oldDir (ws's, before it was renamed
// wisp) to newDir, once, and points config.toml's paths into the old
// folder at the new one: both the absolute form and the ~ form (oldTilde,
// newTilde). A newDir that exists is left alone.
func moveDir(oldDir, newDir, oldTilde, newTilde string) error {
	if _, err := os.Stat(newDir); err == nil {
		return nil
	}
	if _, err := os.Stat(oldDir); err != nil {
		return nil
	}
	if err := os.Rename(oldDir, newDir); err != nil {
		return err
	}
	path := filepath.Join(newDir, "config.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		return nil // no config
	}
	s := string(b)
	for _, r := range [][2]string{{oldDir, newDir}, {oldTilde, newTilde}} {
		s = strings.ReplaceAll(s, r[0]+"/", r[1]+"/")
	}
	if s == string(b) {
		return nil
	}
	return os.WriteFile(path, []byte(s), 0o644)
}
