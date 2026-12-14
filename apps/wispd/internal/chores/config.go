package chores

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"wisp/apps/wispd/internal/compose"
	"wisp/lib/gateway/process"
)

// ConfigEvery is how often the config chore looks at config.toml.
const ConfigEvery = 2 * time.Second

// Stamp is config.toml as a file: whether it is there, its inode and its
// modification time. The config chore reads it again when its stamp
// changes.
type Stamp struct {
	there bool
	id    process.FileID
	mod   time.Time
}

// ConfigStamp is the file at path's Stamp now. wispd takes it just before
// it reads the file as it starts.
func ConfigStamp(path string) Stamp {
	fi, err := os.Stat(path)
	if err != nil {
		return Stamp{}
	}
	return Stamp{there: true, id: process.IDOf(fi), mod: fi.ModTime()}
}

func (s Stamp) same(o Stamp) bool {
	return s.there == o.there && s.mod.Equal(o.mod) && s.id.SameFile(o.id)
}

// Reload is the config chore (F12). Every ConfigEvery it looks at
// config.toml, and when its inode or modification time changed it reads
// it again (Read) and puts what it read in Shared, which wispd's chores,
// its reads and its composer use; the warnings are logged. A file that
// doesn't decode leaves Shared as it was: the error is the chore's, logged
// once, and Error, which wisp doctor shows, until the file decodes. Each
// command reads config.toml for itself, and fails on such a file. After
// each read of a changed file, good or bad, Run calls Changed (nil for
// none) once Error says what it read: wispd pokes its task watch with it.
type Reload struct {
	Path    string
	Seen    Stamp // the file as wispd read it last: its start's ConfigStamp
	Read    func() (compose.Config, []string, error)
	Shared  *compose.Shared
	Logf    func(format string, args ...any)
	Changed func()

	mu  sync.Mutex
	err error // the last read's, nil once one decodes
}

// Run reads config.toml again if it changed since it was last read. While
// it doesn't decode, Run gives the error each time.
func (r *Reload) Run(context.Context) error {
	read, err := r.check()
	if read && r.Changed != nil {
		r.Changed() // outside r.mu: it may read Error
	}
	return err
}

// check is Run's work, under r.mu: read says whether it read the file.
func (r *Reload) check() (read bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now := ConfigStamp(r.Path); !now.same(r.Seen) {
		r.Seen = now
		cfg, warnings, rerr := r.Read()
		r.err, read = rerr, true
		if rerr == nil {
			r.reloaded(cfg, warnings)
		}
	}
	if r.err != nil {
		return read, fmt.Errorf("%s: %w; wispd keeps the previous config", r.Path, r.err)
	}
	return read, nil
}

// reloaded puts cfg in force, and logs it with its warnings.
func (r *Reload) reloaded(cfg compose.Config, warnings []string) {
	r.Shared.Set(cfg)
	if r.Logf != nil {
		r.Logf("config: reloaded %s", r.Path)
		for _, w := range warnings {
			r.Logf("%s", w)
		}
	}
}

// Error is why config.toml, changed since wispd last read it, doesn't
// decode; "" when it does.
func (r *Reload) Error() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		return ""
	}
	return r.err.Error()
}

// Chore is the config chore: every ConfigEvery, not at its start, as
// wispd has just read the file.
func (r *Reload) Chore() Chore {
	return Chore{Name: "config", Every: ConfigEvery, Run: r.Run}
}
