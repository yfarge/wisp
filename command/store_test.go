package command

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/gateway/launchd/launchdtest"
	"wisp/lib/testkit"
)

// A command waits for wispd, which migrated the store when it started.
// wispd answering, nothing kicks launchd.
func TestACommandWaitsForWispd(t *testing.T) {
	d := testkit.Daemon(t)
	if _, err := daemon(context.Background()); err != nil {
		t.Fatalf("daemon: %v", err)
	}
	if n := d.Fake.Kicked(); n != 0 {
		t.Errorf("launchctl kickstart ran %d times, want none: %v", n, d.Fake.Calls())
	}
}

// With wispd down, a command kicks launchd once, waits, and fails with the
// end of wispd's log (Decision 1). It never makes the store.
func TestACommandWithWispdDownKicksAndFails(t *testing.T) {
	state, p := testkit.DaemonState(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", state)
	f := launchdtest.NewFake(t)
	r, err := client.DefaultReach()
	if err != nil {
		t.Fatal(err)
	}
	r.Wait = 100 * time.Millisecond // nothing starts wispd: no need to wait 2 s for it

	if _, err = r.Daemon(context.Background()); err == nil {
		t.Fatal("daemon reached a wispd with wispd down")
	}
	if errs.CodeOf(err) != errs.Internal || !strings.HasPrefix(err.Error(), "wispd isn't answering (") ||
		!strings.Contains(err.Error(), "the end of "+p.Log+":") {
		t.Errorf("err = %v (code %q), want Decision 1's internal error with the log's tail", err, errs.CodeOf(err))
	}
	if n := f.Kicked(); n != 1 {
		t.Errorf("launchctl kickstart ran %d times, want once: %v", n, f.Calls())
	}
	if _, err := os.Stat(p.DB); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the command made the store: %v", err)
	}
}
