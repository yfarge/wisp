// gateway/process/process_test.go
package process

import (
	"os"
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
