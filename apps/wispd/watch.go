package wispd

import (
	"fmt"
	"os"
	"syscall"
	"time"
)

// fileID is what the watch compares: which file is at a path, and for the
// executable, its size and when it was last written.
type fileID struct {
	dev, ino uint64
	size     int64
	mtime    time.Time
}

func idOf(fi os.FileInfo) fileID {
	id := fileID{size: fi.Size(), mtime: fi.ModTime()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		id.dev, id.ino = uint64(st.Dev), st.Ino //nolint:unconvert // Dev is int32 on darwin
	}
	return id
}

// sameFile reports whether two IDs are the same file, whatever was written to it.
func (a fileID) sameFile(b fileID) bool { return a.dev == b.dev && a.ino == b.ino }

// watch notices when wisp's executable, wispd's socket file or the store's
// file is no longer what it was when the daemon started. wisp db restore
// puts another file in the store's place, which wispd then reopens.
type watch struct {
	exe      string // "" when the executable isn't watched
	exeID    fileID
	socket   string
	socketID fileID
	db       string
	dbID     fileID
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
	w.socketID = idOf(fi)
	if fi, err = os.Stat(db); err != nil {
		return nil, fmt.Errorf("check the store's file: %w", err)
	}
	w.dbID = idOf(fi)
	if exe != "" {
		fi, err := os.Stat(exe)
		if err != nil {
			logf("can't read wisp's executable, so a new build won't restart wispd: %v", err)
		} else {
			w.exe, w.exeID = exe, idOf(fi)
		}
	}
	return w, nil
}

// changed says what changed since the daemon started, or "" when nothing did.
// An executable it can't read is being replaced or is gone: it looks again
// next time.
func (w *watch) changed() string {
	if w.exe != "" {
		if fi, err := os.Stat(w.exe); err == nil && idOf(fi) != w.exeID {
			return fmt.Sprintf("wisp's executable %s changed", w.exe)
		}
	}
	fi, err := os.Lstat(w.socket)
	if err != nil {
		return fmt.Sprintf("its socket %s is gone", w.socket)
	}
	if !idOf(fi).sameFile(w.socketID) {
		return fmt.Sprintf("its socket %s was replaced", w.socket)
	}
	if fi, err := os.Stat(w.db); err != nil {
		return fmt.Sprintf("%s is gone", w.db)
	} else if !idOf(fi).sameFile(w.dbID) {
		return fmt.Sprintf("%s was replaced", w.db)
	}
	return ""
}

// ownsSocket reports whether the socket file is still the one the daemon made.
func (w *watch) ownsSocket() bool {
	fi, err := os.Lstat(w.socket)
	return err == nil && idOf(fi).sameFile(w.socketID)
}
