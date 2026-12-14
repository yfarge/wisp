package chores

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The log chore runs at wispd's start and daily. Past 10 MB it copies
// wispd.log to wispd.log.1, in place of the one before, and truncates it,
// so the file launchd writes wispd's output to, opened to append, stays
// the one it writes to. A log of 10 MB or less is left as it is.
func TestTheLogIsRotatedPastTenMegabytes(t *testing.T) {
	if LogsEvery != 24*time.Hour || LogMax != 10<<20 {
		t.Errorf("LogsEvery, LogMax = %v, %d; want a day, 10 MB", LogsEvery, LogMax)
	}
	path := filepath.Join(t.TempDir(), "logs", "wispd.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".1", []byte("the rotation before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	launchd, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer launchd.Close()
	full := bytes.Repeat([]byte("x"), LogMax)
	if _, err := launchd.Write(full); err != nil {
		t.Fatal(err)
	}
	f, l := newFakeTimers(t0), &logged{}
	g := &Logs{Path: path, Logf: l.logf}
	c := g.Chore()
	if c.Name != "logs" || c.Every != LogsEvery || !c.AtStart {
		t.Errorf("the log chore = %q every %v, at start %v; want logs, daily, at start", c.Name, c.Every, c.AtStart)
	}
	r := newRuns()
	run := c.Run
	c.Run = func(ctx context.Context) error { err := run(ctx); _ = r.run(ctx); return err }
	scheduled(t, f, l, c)
	r.wait(t, "at the start")
	size := func(p string) int64 {
		t.Helper()
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Size()
	}
	if size(path) != LogMax {
		t.Errorf("a log of 10 MB is %d bytes after the chore, want it left", size(path))
	}
	if _, err := launchd.Write([]byte("one more line\n")); err != nil {
		t.Fatal(err)
	}
	f.waitMade(t, 1)
	f.advance(LogsEvery)
	r.wait(t, "a day on")
	if got := size(path + ".1"); got != int64(LogMax)+int64(len("one more line\n")) {
		t.Errorf("wispd.log.1 is %d bytes, want the whole log", got)
	}
	if got := size(path); got != 0 {
		t.Errorf("wispd.log is %d bytes, want it truncated", got)
	}
	if _, err := launchd.Write([]byte("after the rotation\n")); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "after the rotation\n" {
		t.Errorf("wispd.log = %q, %v; want launchd's next line at its start", b, err)
	}
	if got := l.all(); len(got) != 1 || got[0] != "rotated "+path+" to "+path+".1" {
		t.Errorf("logged %q, want the rotation once", got)
	}
	if _, err := os.Stat(path + ".1.tmp"); !os.IsNotExist(err) {
		t.Errorf("the copy's temporary file is left: %v", err)
	}
}
