package command

import (
	"fmt"
	"os"
	"path/filepath"

	"wisp/config"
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
		if err := config.MoveDir(oldCfg, newCfg, "~/.config/ws", "~/.config/wisp"); err != nil {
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
