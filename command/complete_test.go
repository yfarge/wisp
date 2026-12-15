package command

import (
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"wisp/lib/domain-orchestration/view"
	"wisp/lib/gateway/launchd/launchdtest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
)

func TestCompleteOffersCommandsThenNames(t *testing.T) {
	names := []string{"ENG-1", "ENG-1/backend", "backend/bench", "bench"}
	cases := []struct {
		line string
		want []string
	}{
		{"wisp ", completeCommands},
		{"ws re", []string{"remove", "rename", "resume"}},
		{"wisp resume ", names},
		{"wisp resume b", []string{"backend/bench", "bench"}},
		{"ws -v archive EN", []string{"ENG-1", "ENG-1/backend"}},
		{"wisp rename ENG-1 ", nil}, // the new name is yours to type
		{"wisp add ", nil},          // a new name
		{"wisp remove bench --f", []string{"--force"}},
		{"wisp list ", nil},
		{"wisp import --", []string{"--dry-run"}},
		{"wisp install-hooks --", []string{"--remove"}},
		{"wisp db ", []string{"restore"}},
		{"wisp db restore ", nil}, // a backup's file name
		{"wisp completion ", []string{"bash", "zsh"}},
		{"wisp pane s", []string{"set-resume", "status"}},
		{"wisp da", []string{"daemon"}},
		{"wisp ag", []string{"agent"}},
		{"wisp agent ", []string{"claude"}},
		{"wisp do", []string{"doctor", "done"}},
		{"wisp doctor ", nil},
		{"wisp daemon ", []string{"install", "logs", "status", "uninstall"}},
		{"wisp daemon install --", []string{"--dry-run"}},
		{"wisp daemon logs -", []string{"--dry-run", "-f", "-n"}},
		{"wisp workflow ", []string{"cancel", "list", "resume", "show"}},
		{"wisp workflow cancel x --", []string{"--abandon", "--all"}},
	}
	for _, c := range cases {
		if got := complete(c.line, names); !reflect.DeepEqual(got, c.want) {
			t.Errorf("complete(%q) = %q, want %q", c.line, got, c.want)
		}
	}
}

// Tab offers each task with a worktree, each of its worktrees as
// <task>/<repo>, and a record from the old layout by its old name.
func TestCompletionNamesAreTasksAndTheirWorktrees(t *testing.T) {
	items := []view.Item{
		*taskItem(),
		{Name: "backend/bench", Repos: []view.RepoRow{{Repo: "backend", Address: "backend/bench", OldLayout: true}}},
		{Name: "empty"}, // no worktree: no row in list or the picker either
	}
	got := namesOf(items)
	want := []string{"ENG-1", "ENG-1/backend", "ENG-1/frontend", "backend/bench"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("names %q, want %q", got, want)
	}
}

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
	addTaskWorktree(t, st, "backend", "feat")
	st.Close()

	if got, want := completeLine(t, "wisp info ", "WISP_FORBID_STORE=1"), []string{"feat", "feat/backend"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Tab after wisp info offers %q, want %q", got, want)
	}
	if n := w.Fake.Kicked(); n != 0 {
		t.Errorf("launchctl kickstart ran %d times, want none: wispd was up", n)
	}
}

// With wispd down, Tab still offers the commands, and no names; it kicks
// launchd without waiting for it. kickQuietly's tests, with their own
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

func TestCompletionScriptCompletesBothNames(t *testing.T) {
	got := completionScript("zsh", "/u/bin/wisp")
	want := "autoload -U +X bashcompinit && bashcompinit && complete -C '/u/bin/wisp' wisp ws\n"
	if got != want {
		t.Errorf("script = %q, want %q", got, want)
	}
}

// wisp _daemon is what launchd runs: Tab never offers it.
func TestCompletionHidesTheDaemon(t *testing.T) {
	for _, line := range []string{"wisp ", "wisp _", "wisp _d"} {
		for _, s := range complete(line, nil) {
			if s == "_daemon" {
				t.Errorf("complete(%q) offers _daemon", line)
			}
		}
	}
}
