// Package spool is the folder where hooks leave events for wispd when it can't take them.
//
// Each event is one file, named by its envelope id. A hook writes it into tmp/
// and renames it into new/, so a reader never sees half a file. wispd drains new/
// and moves what it can't read into bad/; an envelope of a newer format than
// this build reads stays in new/ for a newer wispd.
package spool

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"wisp/lib/wire"
)

// ErrFull means new/ already holds MaxFiles files.
var ErrFull = errors.New("the hook spool is full")

// MaxFiles is the most files new/ may hold.
const MaxFiles = 50000

const ext = ".json"

// Spool is a spool folder.
type Spool struct {
	dir string

	// Seams for the tests.
	writeFile  func(path string, data []byte) (created bool, err error)
	readFile   func(path string) ([]byte, error)
	removeFile func(path string) error
	maxFiles   int

	mu    sync.Mutex
	stuck map[string]error // files in new/ that were applied but couldn't be removed, by name
}

// ownerOf names the uid that owns a folder. The tests replace it.
var ownerOf = func(fi os.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

// Open makes tmp/, new/ and bad/ in dir at mode 0700. It refuses a folder another user owns.
func Open(dir string) (*Spool, error) {
	for _, d := range []string{dir, filepath.Join(dir, "tmp"), filepath.Join(dir, "new"), filepath.Join(dir, "bad")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("make spool folder: %w", err)
		}
		fi, err := os.Lstat(d)
		if err != nil {
			return nil, fmt.Errorf("check spool folder: %w", err)
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("spool folder %s is not a folder", d)
		}
		if uid, ok := ownerOf(fi); !ok || int(uid) != os.Getuid() {
			return nil, fmt.Errorf("spool folder %s is owned by another user", d)
		}
		if fi.Mode().Perm() != 0o700 {
			if err := os.Chmod(d, 0o700); err != nil {
				return nil, fmt.Errorf("make spool folder private: %w", err)
			}
		}
	}
	return &Spool{
		dir:        dir,
		writeFile:  writeNew,
		readFile:   os.ReadFile,
		removeFile: os.Remove,
		maxFiles:   MaxFiles,
		stuck:      map[string]error{},
	}, nil
}

func writeNew(path string, data []byte) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return true, err
	}
	return true, f.Close()
}

func (s *Spool) path(folder, name string) string { return filepath.Join(s.dir, folder, name) }

// Put writes e to tmp/<id>.json, then renames it to new/<id>.json.
// On any failure it removes the temp file it made, and never one it didn't.
// It returns ErrFull at MaxFiles files in new/.
func (s *Spool) Put(e wire.HookEnvelope) (err error) {
	if err := e.Valid(); err != nil {
		return fmt.Errorf("spool a hook event: %w", err)
	}
	data, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode hook event: %w", err)
	}
	n, err := countDir(s.path("new", ""))
	if err != nil {
		return fmt.Errorf("count spooled events: %w", err)
	}
	if n >= s.maxFiles {
		return ErrFull
	}
	name := e.ID + ext
	tmp := s.path("tmp", name)
	created, err := s.writeFile(tmp, data)
	if created {
		defer func() {
			if err != nil {
				if rmErr := os.Remove(tmp); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					err = errors.Join(err, rmErr)
				}
			}
		}()
	}
	if err != nil {
		return fmt.Errorf("write spooled event: %w", err)
	}
	if err := os.Rename(tmp, s.path("new", name)); err != nil {
		return fmt.Errorf("publish spooled event: %w", err)
	}
	return nil
}

// Counts is how many files each folder holds.
type Counts struct{ New, Tmp, Bad int }

// Count counts the files in each folder.
func (s *Spool) Count() (Counts, error) {
	var c Counts
	var err error
	if c.New, err = countDir(s.path("new", "")); err != nil {
		return Counts{}, err
	}
	if c.Tmp, err = countDir(s.path("tmp", "")); err != nil {
		return Counts{}, err
	}
	if c.Bad, err = countDir(s.path("bad", "")); err != nil {
		return Counts{}, err
	}
	return c, nil
}

// CountIn counts the files in dir's new/, tmp/ and bad/ without opening the
// spool: it makes and changes nothing, and a missing folder counts 0.
func CountIn(dir string) (Counts, error) {
	var c Counts
	for _, f := range []struct {
		name string
		n    *int
	}{{"new", &c.New}, {"tmp", &c.Tmp}, {"bad", &c.Bad}} {
		n, err := countDir(filepath.Join(dir, f.name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Counts{}, err
		}
		*f.n = n
	}
	return c, nil
}

func countDir(dir string) (int, error) {
	f, err := os.Open(dir)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	return len(names), err
}
