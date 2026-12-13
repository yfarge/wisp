package spool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"

	"wisp/lib/wire"
)

// putOrdered puts n envelopes in shuffled order and returns their ids in name order.
func putOrdered(t *testing.T, s *Spool, n int) []string {
	t.Helper()
	base := time.Now()
	var ids []string
	envs := make([]wire.HookEnvelope, n)
	for i := range envs {
		envs[i] = envAt(t, base.Add(time.Duration(i)*time.Millisecond))
		ids = append(ids, envs[i].ID)
	}
	order := make([]int, 0, n)
	for i := n - 1; i >= 0; i -= 2 {
		order = append(order, i)
	}
	for i := n - 2; i >= 0; i -= 2 {
		order = append(order, i)
	}
	for _, i := range order {
		if err := s.Put(envs[i]); err != nil {
			t.Fatal(err)
		}
	}
	return ids
}

func TestDrainAppliesInIDOrderInBatches(t *testing.T) {
	s := openSpool(t)
	ids := putOrdered(t, s, 5)
	var batches [][]string
	n, err := s.Drain(context.Background(), 2, func(_ context.Context, envs []wire.HookEnvelope) error {
		var b []string
		for _, e := range envs {
			b = append(b, e.ID)
		}
		batches = append(batches, b)
		return nil
	})
	if err != nil || n != 5 {
		t.Fatalf("Drain = %d, %v; want 5, nil", n, err)
	}
	want := [][]string{ids[0:2], ids[2:4], ids[4:5]}
	if !reflect.DeepEqual(batches, want) {
		t.Errorf("batches = %v, want %v", batches, want)
	}
	if left := names(t, filepath.Join(s.dir, "new")); len(left) != 0 {
		t.Errorf("new/ holds %v", left)
	}
}

func TestDrainKeepsTheFilesWhenApplyFails(t *testing.T) {
	s := openSpool(t)
	ids := putOrdered(t, s, 5)
	boom := errors.New("boom")
	calls := 0
	n, err := s.Drain(context.Background(), 2, func(context.Context, []wire.HookEnvelope) error {
		calls++
		if calls == 2 {
			return boom
		}
		return nil
	})
	if !errors.Is(err, boom) || n != 2 {
		t.Fatalf("Drain = %d, %v; want 2, boom", n, err)
	}
	if calls != 2 {
		t.Errorf("apply ran %d times, want 2", calls)
	}
	var want []string
	for _, id := range ids[2:] {
		want = append(want, id+".json")
	}
	if got := names(t, filepath.Join(s.dir, "new")); !reflect.DeepEqual(got, want) {
		t.Errorf("new/ holds %v, want %v", got, want)
	}
}

func TestDrainMovesWhatItCantReadToBad(t *testing.T) {
	s := openSpool(t)
	good := envAt(t, time.Now())
	if err := s.Put(good); err != nil {
		t.Fatal(err)
	}
	newDir := filepath.Join(s.dir, "new")
	other := envAt(t, time.Now())
	otherJSON, _ := json.Marshal(other)
	unknown := envAt(t, time.Now())
	unknown.Format = 0
	unknownJSON, _ := json.Marshal(unknown)

	target := filepath.Join(t.TempDir(), "target.json")
	if err := os.WriteFile(target, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(string) error{
		"notjson.json":  func(p string) error { return os.WriteFile(p, []byte("nope"), 0o600) },
		"unknown.json":  func(p string) error { return os.WriteFile(p, unknownJSON, 0o600) },
		"misnamed.json": func(p string) error { return os.WriteFile(p, otherJSON, 0o600) },
		"link.json":     func(p string) error { return os.Symlink(target, p) },
		"folder.json":   func(p string) error { return os.Mkdir(p, 0o700) },
	}
	for name, mk := range bad {
		if err := mk(filepath.Join(newDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	var seen []string
	n, err := s.Drain(context.Background(), 10, func(_ context.Context, envs []wire.HookEnvelope) error {
		for _, e := range envs {
			seen = append(seen, e.ID)
		}
		return nil
	})
	if err != nil || n != 1 {
		t.Fatalf("Drain = %d, %v; want 1, nil", n, err)
	}
	if !reflect.DeepEqual(seen, []string{good.ID}) {
		t.Errorf("apply saw %v, want only %s", seen, good.ID)
	}
	if left := names(t, newDir); len(left) != 0 {
		t.Errorf("new/ holds %v", left)
	}
	for name := range bad {
		if _, err := os.Lstat(filepath.Join(s.dir, "bad", name)); err != nil {
			t.Errorf("bad/%s: %v", name, err)
		}
	}
	fi, err := os.Lstat(filepath.Join(s.dir, "bad", "link.json"))
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("link.json was not moved as a link: %v %v", fi, err)
	}
	if data, _ := os.ReadFile(target); string(data) != "untouched" {
		t.Errorf("link target changed: %q", data)
	}
}

// An envelope of a newer format than this build reads stays in new/ for
// the newer wispd that wrote its hook: after a rollback it isn't lost.
func TestDrainLeavesANewerFormatInNew(t *testing.T) {
	s := openSpool(t)
	newer := envAt(t, time.Now())
	newer.Format = wire.EnvelopeFormat + 1
	data, _ := json.Marshal(newer)
	name := newer.ID + ext
	if err := os.WriteFile(filepath.Join(s.dir, "new", name), data, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		n, err := s.Drain(context.Background(), 10, func(context.Context, []wire.HookEnvelope) error {
			t.Fatal("apply saw an envelope of a newer format")
			return nil
		})
		if err != nil || n != 0 {
			t.Fatalf("Drain = %d, %v; want 0, nil", n, err)
		}
	}
	if left := names(t, filepath.Join(s.dir, "new")); len(left) != 1 || left[0] != name {
		t.Errorf("new/ holds %v, want %s", left, name)
	}
	if left := names(t, filepath.Join(s.dir, "bad")); len(left) != 0 {
		t.Errorf("bad/ holds %v", left)
	}
}

// An entry another process removes while Drain works is gone, not an error,
// and the rest of the spool still drains.
func TestDrainCarriesOnWhenAnEntryVanishes(t *testing.T) {
	for _, tc := range []struct {
		name string
		read func(path string) ([]byte, error) // removes the entry, then reads it
	}{
		{"before it is read", func(path string) ([]byte, error) {
			if err := os.Remove(path); err != nil {
				return nil, err
			}
			return os.ReadFile(path)
		}},
		{"before it moves to bad", func(path string) ([]byte, error) {
			if err := os.Remove(path); err != nil {
				return nil, err
			}
			return []byte("not an envelope"), nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openSpool(t)
			good := envAt(t, time.Now())
			if err := s.Put(good); err != nil {
				t.Fatal(err)
			}
			// "0" sorts before an id, so Drain meets it first.
			gone := filepath.Join(s.dir, "new", "0-gone.json")
			if err := os.WriteFile(gone, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			s.readFile = func(path string) ([]byte, error) {
				if path == gone {
					return tc.read(path)
				}
				return os.ReadFile(path)
			}
			var seen []string
			n, err := s.Drain(context.Background(), 10, func(_ context.Context, envs []wire.HookEnvelope) error {
				for _, e := range envs {
					seen = append(seen, e.ID)
				}
				return nil
			})
			if err != nil || n != 1 || !reflect.DeepEqual(seen, []string{good.ID}) {
				t.Fatalf("Drain = %d, %v, applied %v; want 1, nil, [%s]", n, err, seen, good.ID)
			}
			if left := names(t, filepath.Join(s.dir, "bad")); len(left) != 0 {
				t.Errorf("bad/ holds %v", left)
			}
		})
	}
}

// A read that fails for a reason other than the file's content leaves the
// entry in new/ for the next drain, and Drain reports it.
func TestDrainLeavesAnEntryItCouldntReadForTheNextDrain(t *testing.T) {
	s := openSpool(t)
	e := envAt(t, time.Now())
	if err := s.Put(e); err != nil {
		t.Fatal(err)
	}
	s.readFile = func(string) ([]byte, error) { return nil, syscall.EIO }
	applied := 0
	apply := func(_ context.Context, envs []wire.HookEnvelope) error {
		applied += len(envs)
		return nil
	}
	n, err := s.Drain(context.Background(), 10, apply)
	if !errors.Is(err, syscall.EIO) || n != 0 {
		t.Fatalf("Drain = %d, %v; want 0 and EIO", n, err)
	}
	if left := names(t, filepath.Join(s.dir, "bad")); len(left) != 0 {
		t.Errorf("bad/ holds %v", left)
	}
	if left := names(t, filepath.Join(s.dir, "new")); len(left) != 1 {
		t.Errorf("new/ holds %v, want the entry", left)
	}

	s.readFile = os.ReadFile
	if n, err := s.Drain(context.Background(), 10, apply); err != nil || n != 1 {
		t.Fatalf("next Drain = %d, %v; want 1, nil", n, err)
	}
}

func TestDrainDoesntApplyTwiceWhenRemovingFails(t *testing.T) {
	s := openSpool(t)
	putOrdered(t, s, 3)
	boom := errors.New("cannot remove")
	s.removeFile = func(string) error { return boom }
	applied := 0
	apply := func(_ context.Context, envs []wire.HookEnvelope) error {
		applied += len(envs)
		return nil
	}
	n, err := s.Drain(context.Background(), 10, apply)
	if !errors.Is(err, boom) || n != 3 {
		t.Fatalf("first Drain = %d, %v; want 3, error", n, err)
	}
	n, err = s.Drain(context.Background(), 10, apply)
	if !errors.Is(err, boom) || n != 0 {
		t.Fatalf("second Drain = %d, %v; want 0, error", n, err)
	}
	if applied != 3 {
		t.Errorf("apply saw %d envelopes, want 3", applied)
	}
	if left := names(t, filepath.Join(s.dir, "new")); len(left) != 3 {
		t.Errorf("new/ holds %d files, want 3", len(left))
	}
}

func TestDrainStopsWhenTheContextEnds(t *testing.T) {
	s := openSpool(t)
	putOrdered(t, s, 5)
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	n, err := s.Drain(ctx, 2, func(context.Context, []wire.HookEnvelope) error {
		calls++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || n != 2 || calls != 1 {
		t.Fatalf("Drain = %d, %v after %d calls; want 2, canceled, 1", n, err, calls)
	}
	if left := names(t, filepath.Join(s.dir, "new")); len(left) != 3 {
		t.Errorf("new/ holds %d files, want 3", len(left))
	}
}

func TestSweepRemovesOnlyStaleTempFiles(t *testing.T) {
	s := openSpool(t)
	now := time.Now()
	for name, age := range map[string]time.Duration{"old.json": time.Hour, "older.json": 2 * time.Hour, "fresh.json": time.Second} {
		p := filepath.Join(s.dir, "tmp", name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	keep := filepath.Join(s.dir, "new", "old.json")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(keep, now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	removed, err := s.Sweep(now, 30*time.Minute)
	if err != nil || removed != 2 {
		t.Fatalf("Sweep = %d, %v; want 2, nil", removed, err)
	}
	if got := names(t, filepath.Join(s.dir, "tmp")); !reflect.DeepEqual(got, []string{"fresh.json"}) {
		t.Errorf("tmp/ holds %v", got)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("Sweep touched new/: %v", err)
	}
}
