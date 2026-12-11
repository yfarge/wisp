// gateway/process/process_test.go
package process

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSpawnDetachedSetsSetsid(t *testing.T) {
	cmd := detachedCmd([]string{"echo", "hi"})
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Fatalf("SysProcAttr = %+v, want Setsid", cmd.SysProcAttr)
	}
	if len(cmd.Args) != 2 || cmd.Args[0] != "echo" || cmd.Args[1] != "hi" {
		t.Errorf("Args = %v", cmd.Args)
	}
}

// The child only touches a file after the call has returned; the test waits
// for the file and signals nothing.
func TestSpawnDetachedOutlivesParent(t *testing.T) {
	done := filepath.Join(t.TempDir(), "done")
	if err := SpawnDetached([]string{"sh", "-c", "sleep 1; touch " + done}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(done); err == nil {
		t.Fatal("the child had already finished when SpawnDetached returned")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(done); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the detached child never finished")
}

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
	if !Alive(self, started) {
		t.Errorf("Alive(self, %q) = false, want true", started)
	}
	if Alive(self, "Mon Jan  1 00:00:00 2001") {
		t.Error("Alive(self, another start time) = true, want false")
	}
	if Alive(self, "") {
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
	if Alive(pid, started) {
		t.Errorf("Alive(finished child %d) = true, want false", pid)
	}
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
