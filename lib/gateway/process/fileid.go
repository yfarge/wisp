package process

import (
	"os"
	"syscall"
	"time"
)

// FileID is which file is at a path, with its size and when it was last
// written: an install that puts another file in the place, or writes the
// one there, changes it, whatever time it keeps. wispd's watch and a
// command's check that its wisp was replaced compare the same thing.
type FileID struct {
	dev, ino uint64
	size     int64
	mtime    time.Time
}

// IDOf is the FileID fi describes.
func IDOf(fi os.FileInfo) FileID {
	id := FileID{size: fi.Size(), mtime: fi.ModTime()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		id.dev, id.ino = uint64(st.Dev), st.Ino //nolint:unconvert // Dev is int32 on darwin
	}
	return id
}

// FileIDOf is the FileID of the file at path, following a link.
func FileIDOf(path string) (FileID, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return FileID{}, err
	}
	return IDOf(fi), nil
}

// SameFile reports whether two IDs are the same file, whatever was
// written to it.
func (a FileID) SameFile(b FileID) bool { return a.dev == b.dev && a.ino == b.ino }
