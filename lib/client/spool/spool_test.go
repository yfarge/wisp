package spool

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"syscall"
	"testing"
	"time"

	"wisp/lib/wire"
)

func openSpool(t *testing.T) *Spool {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "spool"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func envAt(t *testing.T, at time.Time) wire.HookEnvelope {
	t.Helper()
	e, err := wire.NewEnvelope("claude", "Stop", []byte(`{"n":1}`), at)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func skipIfRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
}

func TestOpenMakesPrivateFolders(t *testing.T) {
	s := openSpool(t)
	for _, f := range []string{"", "tmp", "new", "bad"} {
		fi, err := os.Stat(filepath.Join(s.dir, f))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o700 {
			t.Errorf("%q mode = %v, want 0700", f, fi.Mode().Perm())
		}
	}
}

func TestOpenRefusesAFolderAnotherUserOwns(t *testing.T) {
	old := ownerOf
	t.Cleanup(func() { ownerOf = old })
	ownerOf = func(os.FileInfo) (uint32, bool) { return uint32(os.Getuid()) + 1, true }
	if _, err := Open(filepath.Join(t.TempDir(), "spool")); err == nil {
		t.Fatal("Open accepted a folder another user owns")
	}
}

func TestPutLeavesOneFileNamedByItsID(t *testing.T) {
	s := openSpool(t)
	e := envAt(t, time.Now())
	if err := s.Put(e); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.dir, "new", e.ID+".json")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got wire.HookEnvelope
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != e.ID || got.Event != e.Event || string(got.Payload) != string(e.Payload) || !got.At.Equal(e.At) {
		t.Errorf("round trip changed the envelope: %+v vs %+v", got, e)
	}
	if left := names(t, filepath.Join(s.dir, "tmp")); len(left) != 0 {
		t.Errorf("tmp/ holds %v", left)
	}
}

func TestPutsAtOnceDontInterleave(t *testing.T) {
	s := openSpool(t)
	var wg sync.WaitGroup
	errs := make(chan error, 50)
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e, err := wire.NewEnvelope("claude", "Stop", []byte(`{"pad":"xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"}`), time.Now())
			if err != nil {
				errs <- err
				return
			}
			errs <- s.Put(e)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	files := names(t, filepath.Join(s.dir, "new"))
	if len(files) != 50 {
		t.Fatalf("new/ holds %d files, want 50", len(files))
	}
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(s.dir, "new", f))
		if err != nil {
			t.Fatal(err)
		}
		var e wire.HookEnvelope
		if err := json.Unmarshal(data, &e); err != nil || e.Valid() != nil {
			t.Errorf("%s doesn't parse: %v %v", f, err, e.Valid())
		}
	}
}

func TestPutRemovesItsTempFileWhenTheWriteFails(t *testing.T) {
	s := openSpool(t)
	s.writeFile = func(path string, data []byte) (bool, error) {
		// Leave a partial file behind, as a full disk does.
		if err := os.WriteFile(path, data[:1], 0o600); err != nil {
			return false, err
		}
		return true, syscall.ENOSPC
	}
	err := s.Put(envAt(t, time.Now()))
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("Put = %v, want ENOSPC", err)
	}
	for _, f := range []string{"tmp", "new"} {
		if left := names(t, filepath.Join(s.dir, f)); len(left) != 0 {
			t.Errorf("%s/ holds %v", f, left)
		}
	}
}

// A temp file of the same name that this Put didn't make is another
// writer's, and stays.
func TestPutLeavesATempFileItDidntMake(t *testing.T) {
	s := openSpool(t)
	e := envAt(t, time.Now())
	theirs := filepath.Join(s.dir, "tmp", e.ID+".json")
	if err := os.WriteFile(theirs, []byte("theirs"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(e); !errors.Is(err, os.ErrExist) {
		t.Fatalf("Put = %v, want ErrExist", err)
	}
	if b, err := os.ReadFile(theirs); err != nil || string(b) != "theirs" {
		t.Errorf("the other writer's temp file = %q, %v", b, err)
	}
}

func TestPutIntoAFolderItCantWriteFailsCleanly(t *testing.T) {
	skipIfRoot(t)
	s := openSpool(t)
	newDir := filepath.Join(s.dir, "new")
	if err := os.Chmod(newDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(newDir, 0o700) })
	if err := s.Put(envAt(t, time.Now())); err == nil {
		t.Fatal("Put into a read-only new/ succeeded")
	}
	if left := names(t, filepath.Join(s.dir, "tmp")); len(left) != 0 {
		t.Errorf("tmp/ holds %v", left)
	}
}

func TestPutRefusesAFullSpool(t *testing.T) {
	s := openSpool(t)
	s.maxFiles = 3
	for i := 0; i < 3; i++ {
		if err := s.Put(envAt(t, time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Put(envAt(t, time.Now())); !errors.Is(err, ErrFull) {
		t.Fatalf("fourth Put = %v, want ErrFull", err)
	}
	c, err := s.Count()
	if err != nil {
		t.Fatal(err)
	}
	if c != (Counts{New: 3}) {
		t.Errorf("counts = %+v, want 3 in new/ only", c)
	}
}

func TestPutRefusesAnInvalidEnvelope(t *testing.T) {
	s := openSpool(t)
	if err := s.Put(wire.HookEnvelope{}); err == nil {
		t.Fatal("Put accepted an empty envelope")
	}
	if c, _ := s.Count(); c != (Counts{}) {
		t.Errorf("counts = %+v, want none", c)
	}
}

func TestCountCountsEachFolder(t *testing.T) {
	s := openSpool(t)
	for _, f := range []struct {
		dir string
		n   int
	}{{"new", 2}, {"tmp", 3}, {"bad", 1}} {
		for i := 0; i < f.n; i++ {
			if err := os.WriteFile(filepath.Join(s.dir, f.dir, fmt.Sprint(i)), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	c, err := s.Count()
	if err != nil {
		t.Fatal(err)
	}
	if c != (Counts{New: 2, Tmp: 3, Bad: 1}) {
		t.Errorf("counts = %+v", c)
	}
}

// CountIn counts without opening the spool, so it makes and changes nothing.
func TestCountInMakesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "spool")
	if err := os.MkdirAll(filepath.Join(dir, "new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new", "a.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := CountIn(dir)
	if err != nil || c != (Counts{New: 1}) {
		t.Fatalf("CountIn = %+v, %v; want 1 new", c, err)
	}
	if got := names(t, dir); !reflect.DeepEqual(got, []string{"new"}) {
		t.Errorf("spool holds %v, want only new/", got)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("spool's mode changed: %v %v", fi.Mode().Perm(), err)
	}
}
