package e2e

import (
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/gateway/launchd/launchdtest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
)

// completeLine runs the test build of wisp as the shell does to complete
// line, with env added to this test's environment, and gives what it
// offers.
func completeLine(t *testing.T, line string, env ...string) []string {
	t.Helper()
	cmd := exec.Command(testkit.Wisp(t))
	cmd.Env = append(os.Environ(), append([]string{"COMP_LINE=" + line, "COMP_POINT=" + strconv.Itoa(len(line))}, env...)...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("completing %q: %v", line, err)
	}
	return strings.Fields(string(out))
}

// Tab reads the names through wispd, never the store.
func TestCompletionNamesTasksThroughWispd(t *testing.T) {
	w := testkit.Daemon(t)
	st, err := sqlite.OpenCurrent(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	addtest.Worktree(t, st, "backend", "feat")
	st.Close()

	if got, want := completeLine(t, "wisp info ", "WISP_FORBID_STORE=1"), []string{"feat", "feat/backend"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Tab after wisp info offers %q, want %q", got, want)
	}
	if n := w.Fake.Kicked(); n != 0 {
		t.Errorf("launchctl kickstart ran %d times, want none: wispd was up", n)
	}
}

// With wispd down, Tab still offers the commands, and no names; it kicks
// launchd without waiting for it. client.KickQuietly's tests, with their own
// clock, cover the kicks' 2 s spacing.
func TestCompletionWithWispdDownOffersCommandsOnly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	state, _ := testkit.DaemonState(t)
	t.Setenv("XDG_STATE_HOME", state)
	f := launchdtest.NewFake(t)

	if got := completeLine(t, "wisp ", "WISP_FORBID_STORE=1"); !reflect.DeepEqual(got, completeCommands) {
		t.Errorf("Tab after wisp offers %q, want the commands", got)
	}
	f.WaitCalls(1)
	if n := f.Kicked(); n != 1 {
		t.Errorf("launchctl kickstart ran %d times, want once", n)
	}
	if got := completeLine(t, "wisp info ", "WISP_FORBID_STORE=1"); len(got) != 0 {
		t.Errorf("Tab after wisp info offers %q, want nothing", got)
	}
}

// completeCommands are the commands Tab offers, as the CLI lists them:
// internal ones are left out.
var completeCommands = []string{"about", "add", "agent", "archive", "completion", "daemon", "db", "doctor", "done", "explain", "import", "info", "install-hooks",
	"jump", "list", "pane", "pick", "prune", "remove", "rename", "resume", "setup", "tmux-init", "workflow"}
