//go:build darwin

package trash

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// BSD file flags exist only on macOS, where wisp runs.
func TestPurgeRetriesAnEntryThatFailsOnce(t *testing.T) {
	retryDelay = 300 * time.Millisecond
	t.Cleanup(func() { retryDelay = 5 * time.Second })
	trash := t.TempDir()
	p := trashEntry(t, trash, "backend-busy-1", "locked.txt")
	// An undeletable file stands in for a process still writing into the
	// folder; it's let go before the retry.
	locked := filepath.Join(p, "locked.txt")
	if err := syscall.Chflags(locked, 0x2); err != nil { // UF_IMMUTABLE
		t.Skip("chflags:", err)
	}
	t.Cleanup(func() { _ = syscall.Chflags(locked, 0) })                               // best-effort: the purge normally cleared it already
	go func() { time.Sleep(100 * time.Millisecond); _ = syscall.Chflags(locked, 0) }() // a failure shows up as the purge failing

	if _, err := Purge(trash, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Errorf("%s wasn't retried: %v", p, err)
	}
}

// A repository's main checkout holds every branch, stash and reflog: wisp
// never deletes one.
