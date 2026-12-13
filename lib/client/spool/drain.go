package spool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"wisp/lib/wire"
)

type pending struct {
	name string
	env  wire.HookEnvelope
}

// Drain reads new/ in name order, hands apply up to batch envelopes at a time,
// and removes a batch's files once apply returns nil. It stops at the first
// apply error, keeping that batch and the rest. Entries it can't use go to
// bad/; an envelope of a newer format stays in new/ for a newer wispd. An entry it couldn't read stays for the next drain, and Drain reports
// it; one that is gone since Drain listed new/ is skipped.
//
// When removing an applied file fails, Drain skips that file for the rest of
// the process's life and reports the error, so apply must be idempotent by id.
func (s *Spool) Drain(ctx context.Context, batch int, apply func(context.Context, []wire.HookEnvelope) error) (applied int, err error) {
	if batch < 1 {
		batch = 1
	}
	entries, err := os.ReadDir(s.path("new", ""))
	if err != nil {
		return 0, fmt.Errorf("read spool: %w", err)
	}
	var removeErrs []error
	flush := func(group []pending) error {
		envs := make([]wire.HookEnvelope, len(group))
		for i, p := range group {
			envs[i] = p.env
		}
		if err := apply(ctx, envs); err != nil {
			return fmt.Errorf("apply spooled events: %w", err)
		}
		applied += len(group)
		for _, p := range group {
			if err := s.removeFile(s.path("new", p.name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				err = fmt.Errorf("remove applied event %s: %w", p.name, err)
				s.mu.Lock()
				s.stuck[p.name] = err
				s.mu.Unlock()
				removeErrs = append(removeErrs, err)
			}
		}
		return nil
	}
	var readErrs []error
	finish := func(err error) (int, error) {
		errs := append([]error{err}, readErrs...)
		return applied, errors.Join(append(errs, removeErrs...)...)
	}

	var group []pending
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return finish(err)
		}
		name := entry.Name()
		if s.isStuck(name) {
			continue
		}
		env, bad, err := s.read(name)
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue // gone since ReadDir
		case env.Newer():
			continue // for a newer wispd: kept after a rollback
		case err != nil:
			readErrs = append(readErrs, fmt.Errorf("read spooled event %s: %w", name, err))
			continue
		case bad:
			if err := s.moveToBad(name); err != nil {
				return finish(err)
			}
			continue
		}
		group = append(group, pending{name, env})
		if len(group) == batch {
			if err := flush(group); err != nil {
				return finish(err)
			}
			group = nil
		}
	}
	if len(group) > 0 {
		if err := ctx.Err(); err != nil {
			return finish(err)
		}
		if err := flush(group); err != nil {
			return finish(err)
		}
	}
	// Report files an earlier Drain couldn't remove, too.
	s.mu.Lock()
	for _, e := range s.stuck {
		if !containsErr(removeErrs, e) {
			removeErrs = append(removeErrs, e)
		}
	}
	s.mu.Unlock()
	return finish(nil)
}

func containsErr(errs []error, e error) bool {
	for _, x := range errs {
		if x == e {
			return true
		}
	}
	return false
}

func (s *Spool) isStuck(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.stuck[name]
	return ok
}

// read returns the envelope in new/<name>. bad is true when the entry is not
// a regular file holding a valid envelope named by its id. err is set when it
// couldn't be read at all. It never follows a link.
func (s *Spool) read(name string) (e wire.HookEnvelope, bad bool, err error) {
	path := s.path("new", name)
	fi, err := os.Lstat(path)
	if err != nil {
		return e, false, err
	}
	if !fi.Mode().IsRegular() {
		return e, true, nil
	}
	data, err := s.readFile(path)
	if err != nil {
		return e, false, err
	}
	if err := json.Unmarshal(data, &e); err != nil {
		return wire.HookEnvelope{}, true, nil
	}
	if e.Newer() {
		return wire.HookEnvelope{Format: e.Format}, false, nil
	}
	if e.Valid() != nil || name != e.ID+ext {
		return wire.HookEnvelope{}, true, nil
	}
	return e, false, nil
}

// moveToBad renames new/<name> into bad/, as a link if it is one, never
// following it. An entry that is gone from new/ already is not an error.
func (s *Spool) moveToBad(name string) error {
	src, dst := s.path("new", name), s.path("bad", name)
	if _, err := os.Lstat(dst); err == nil {
		dst = s.path("bad", name+"."+strconv.FormatInt(time.Now().UnixNano(), 36))
	}
	err := os.Rename(src, dst)
	if errors.Is(err, os.ErrNotExist) {
		if _, lerr := os.Lstat(src); errors.Is(lerr, os.ErrNotExist) {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("move %s to bad: %w", name, err)
	}
	return nil
}

// Sweep removes files in tmp/ older than olderThan: hooks killed mid-write.
func (s *Spool) Sweep(now time.Time, olderThan time.Duration) (removed int, err error) {
	entries, err := os.ReadDir(s.path("tmp", ""))
	if err != nil {
		return 0, fmt.Errorf("read spool temp folder: %w", err)
	}
	var errs []error
	for _, entry := range entries {
		path := s.path("tmp", entry.Name())
		fi, err := os.Lstat(path)
		if err != nil || fi.IsDir() {
			continue
		}
		if now.Sub(fi.ModTime()) <= olderThan {
			continue
		}
		if err := s.removeFile(path); err != nil {
			errs = append(errs, fmt.Errorf("sweep %s: %w", entry.Name(), err))
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}
