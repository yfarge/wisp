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
// apply error, keeping that batch and the rest. Unreadable entries go to bad/.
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
	finish := func(err error) (int, error) {
		return applied, errors.Join(append([]error{err}, removeErrs...)...)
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
		env, ok := s.read(name)
		if !ok {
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

// read returns the envelope in new/<name>, or false when the entry is not a
// regular file holding a valid envelope named by its id. It never follows a link.
func (s *Spool) read(name string) (wire.HookEnvelope, bool) {
	path := s.path("new", name)
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return wire.HookEnvelope{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return wire.HookEnvelope{}, false
	}
	var e wire.HookEnvelope
	if err := json.Unmarshal(data, &e); err != nil || e.Valid() != nil {
		return wire.HookEnvelope{}, false
	}
	if name != e.ID+ext {
		return wire.HookEnvelope{}, false
	}
	return e, true
}

// moveToBad renames new/<name> into bad/, as a link if it is one, never following it.
func (s *Spool) moveToBad(name string) error {
	dst := s.path("bad", name)
	if _, err := os.Lstat(dst); err == nil {
		dst = s.path("bad", name+"."+strconv.FormatInt(time.Now().UnixNano(), 36))
	}
	if err := os.Rename(s.path("new", name), dst); err != nil {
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
