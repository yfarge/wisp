package wispd

import (
	"fmt"
	"os"

	"wisp/lib/gateway/process"
)

// watch notices when wisp's executable, wispd's socket file or the store's
// file is no longer what it was when the daemon started. wisp db restore
// puts another file in the store's place, which wispd then reopens.
type watch struct {
	exe      string // "" when the executable isn't watched
	exeID    process.FileID
	socket   string
	socketID process.FileID
	db       string
	dbID     process.FileID
}

// newWatch records the executable, the socket and the store's file as they
// are now. When the executable can't be read it isn't watched, and logf
// says so.
func newWatch(exe, socket, db string, logf func(string, ...any)) (*watch, error) {
	w := &watch{socket: socket, db: db}
	fi, err := os.Lstat(socket)
	if err != nil {
		return nil, fmt.Errorf("check the socket: %w", err)
	}
	w.socketID = process.IDOf(fi)
	if fi, err = os.Stat(db); err != nil {
		return nil, fmt.Errorf("check the store's file: %w", err)
	}
	w.dbID = process.IDOf(fi)
	if exe != "" {
		fi, err := os.Stat(exe)
		if err != nil {
			logf("can't read wisp's executable, so a new build won't restart wispd: %v", err)
		} else {
			w.exe, w.exeID = exe, process.IDOf(fi)
		}
	}
	return w, nil
}

// changed says what changed since the daemon started, or "" when nothing did.
// An executable it can't read is being replaced or is gone: it looks again
// next time.
func (w *watch) changed() string {
	if w.exe != "" {
		if fi, err := os.Stat(w.exe); err == nil && process.IDOf(fi) != w.exeID {
			return fmt.Sprintf("wisp's executable %s changed", w.exe)
		}
	}
	fi, err := os.Lstat(w.socket)
	if err != nil {
		return fmt.Sprintf("its socket %s is gone", w.socket)
	}
	if !process.IDOf(fi).SameFile(w.socketID) {
		return fmt.Sprintf("its socket %s was replaced", w.socket)
	}
	if fi, err := os.Stat(w.db); err != nil {
		return fmt.Sprintf("%s is gone", w.db)
	} else if !process.IDOf(fi).SameFile(w.dbID) {
		return fmt.Sprintf("%s was replaced", w.db)
	}
	return ""
}

// ownsSocket reports whether the socket file is still the one the daemon made.
func (w *watch) ownsSocket() bool {
	fi, err := os.Lstat(w.socket)
	return err == nil && process.IDOf(fi).SameFile(w.socketID)
}
