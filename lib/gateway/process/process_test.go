// gateway/process/process_test.go
package process

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestListeningEmptyWhenFree(t *testing.T) {
	out, _ := Listening(58930)
	if len(out) != 0 {
		t.Errorf("Listening on a free range = %q, want nothing", out)
	}
}

func TestSelfIsAnAbsolutePath(t *testing.T) {
	if p := Self(); !filepath.IsAbs(p) {
		t.Errorf("Self() = %q, want an absolute path", p)
	}
}

// The child is one the test starts and waits for itself; nothing is
// signalled.
func TestAliveNeedsTheSameStartTime(t *testing.T) {
	self := os.Getpid()
	started, err := Started(self)
	if err != nil || started == "" {
		t.Fatalf("Started(self) = %q, %v; want a start time", started, err)
	}
	alive := func(pid int, started string) bool {
		t.Helper()
		ok, err := Alive(pid, started)
		if err != nil {
			t.Fatalf("Alive(%d, %q): %v", pid, started, err)
		}
		return ok
	}
	if !alive(self, started) {
		t.Errorf("Alive(self, %q) = false, want true", started)
	}
	if alive(self, "Mon Jan  1 00:00:00 2001") {
		t.Error("Alive(self, another start time) = true, want false")
	}
	if alive(self, "") {
		t.Error(`Alive(self, "") = true, want false`)
	}
	child := exec.Command("true")
	if err := child.Run(); err != nil {
		t.Fatal(err)
	}
	pid := child.ProcessState.Pid()
	if got, err := Started(pid); got != "" || err != nil {
		t.Errorf("Started(finished child %d) = %q, %v; want \"\", nil", pid, got, err)
	}
	if alive(pid, started) {
		t.Errorf("Alive(finished child %d) = true, want false", pid)
	}
}

// fakePS puts a ps on PATH that prints stderr's text and exits with code.
func fakePS(t *testing.T, stderr string, code int) {
	t.Helper()
	dir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s' '%s' >&2\nexit %d\n", stderr, code)
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

// A ps that can't run, or fails saying why, is an error, not a process
// that stopped: the caller can't tell. ps's own words are kept.
func TestAFailingPsIsAnError(t *testing.T) {
	self := os.Getpid()
	started, err := Started(self)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("no ps", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if ok, err := Alive(self, started); err == nil || ok {
			t.Errorf("Alive with no ps = %v, %v; want an error", ok, err)
		}
	})
	t.Run("ps says why", func(t *testing.T) {
		fakePS(t, "ps: out of memory", 1)
		if _, err := Started(self); err == nil || !strings.Contains(err.Error(), "ps: out of memory") {
			t.Errorf("Started = %v; want an error with ps's stderr", err)
		}
		if ok, err := Alive(self, started); err == nil || ok {
			t.Errorf("Alive = %v, %v; want an error", ok, err)
		}
	})
	t.Run("no such pid", func(t *testing.T) {
		fakePS(t, "", 1)
		if ok, err := Alive(self, started); err != nil || ok {
			t.Errorf("Alive with ps finding nothing = %v, %v; want false, nil", ok, err)
		}
	})
}

// Started reads the time in UTC and the C locale, so the text doesn't
// change with the caller's time zone or language.
func TestStartedDoesntDependOnTheTimeZone(t *testing.T) {
	t.Setenv("TZ", "UTC")
	utc, err := Started(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TZ", "Asia/Tokyo")
	t.Setenv("LC_ALL", "fr_FR.UTF-8")
	if other, err := Started(os.Getpid()); err != nil || other != utc {
		t.Errorf("Started under TZ=Asia/Tokyo = %q, %v; want %q", other, err, utc)
	}
}

// ps prints start times in the local time zone: a recorded agent mustn't
// look like a different process after the Mac changes zone.
func TestStartTimesDontDependOnTheTimeZone(t *testing.T) {
	pid := os.Getpid()
	t.Setenv("TZ", "America/Chicago")
	chicago := StartTimesOf(context.Background(), []int{pid})[pid]
	t.Setenv("TZ", "Asia/Tokyo")
	tokyo := StartTimesOf(context.Background(), []int{pid})[pid]
	if chicago == "" || chicago != tokyo {
		t.Errorf("start time %q in Chicago, %q in Tokyo", chicago, tokyo)
	}
}

// ps formats start times by the locale too, and a hook and the check can
// run with different ones.
func TestStartTimesDontDependOnTheLocale(t *testing.T) {
	pid := os.Getpid()
	t.Setenv("LC_ALL", "en_US.UTF-8")
	us := StartTimesOf(context.Background(), []int{pid})[pid]
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	de := StartTimesOf(context.Background(), []int{pid})[pid]
	if us == "" || us != de {
		t.Errorf("start time %q in en_US, %q in de_DE", us, de)
	}
}

// BenchmarkProcs is one read of the process table: what caller.Decide
// pays for a caller with no token and no AI_AGENT.
func BenchmarkProcs(b *testing.B) {
	for b.Loop() {
		if _, err := Procs(context.Background()); err != nil {
			b.Fatal(err)
		}
	}
}
