package command

import (
	"fmt"
	"os"
	"path/filepath"

	"wisp/config"
	"wisp/store"
)

// MoveFromWs moves ws's folders to wisp's, once, on wisp's first run:
// ~/.config/ws to ~/.config/wisp and the state folder to wisp's.
func MoveFromWs() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	oldCfg, newCfg := filepath.Join(home, ".config", "ws"), filepath.Join(home, ".config", "wisp")
	if _, err := os.Stat(oldCfg); err == nil {
		if err := config.MoveDir(oldCfg, newCfg, "~/.config/ws", "~/.config/wisp"); err != nil {
			fmt.Fprintf(os.Stderr, "wisp: warning: moving %s to %s: %v\n", oldCfg, newCfg, err)
		}
	}
	oldState, newState := store.LegacyDir(), filepath.Dir(store.DefaultPath())
	if _, err := os.Stat(oldState); err == nil {
		// Going on would open a new, empty database in place of the old one.
		if err := store.MoveState(oldState, newState); err != nil {
			fatal("couldn't move ws's state from %s to %s: %v\nNothing was deleted. Fix that and run wisp again; it tries the move again.", oldState, newState, err)
		}
	}
}
