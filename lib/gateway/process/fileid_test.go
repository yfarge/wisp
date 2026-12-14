package process

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A file's ID is the same while nothing writes to it. Another file put in
// its place is another ID, even with the same size and time, as cp -p and
// install -p leave them; so is the same file written again.
func TestFileIDTellsAnotherFileInThePlace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wisp")
	if err := os.WriteFile(path, []byte("build a"), 0o755); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	first, err := FileIDOf(path)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := FileIDOf(path); err != nil || again != first {
		t.Errorf("FileIDOf again = %+v, %v; want %+v", again, err, first)
	}
	// An install that keeps the time: a new file, renamed into place.
	next := filepath.Join(dir, "wisp.new")
	if err := os.WriteFile(next, []byte("build b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(next, at, at); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, path); err != nil {
		t.Fatal(err)
	}
	replaced, err := FileIDOf(path)
	if err != nil || replaced == first || replaced.SameFile(first) {
		t.Errorf("after an install keeping the time, FileIDOf = %+v, %v; want another file than %+v", replaced, err, first)
	}
	// The same file written again.
	if err := os.WriteFile(path, []byte("build c, longer"), 0o755); err != nil {
		t.Fatal(err)
	}
	if rewritten, err := FileIDOf(path); err != nil || rewritten == replaced || !rewritten.SameFile(replaced) {
		t.Errorf("after a write, FileIDOf = %+v, %v; want the same file, changed", rewritten, err)
	}
	if _, err := FileIDOf(filepath.Join(dir, "gone")); err == nil {
		t.Error("FileIDOf a file that isn't there succeeded")
	}
}
