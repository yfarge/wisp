package ports

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/process"
)

var (
	asUser = actor.With(context.Background(), actor.Actor{Kind: actor.User})
	// asAgentOfA is task A's agent, whose scope is A alone.
	asAgentOfA = actor.With(context.Background(), actor.Actor{Kind: actor.Agent, TaskID: string(taskA),
		Scope: actor.Scope{Tasks: []string{string(taskA)}}})
)

// The services refuse with no caller, and an agent on its own task, and
// change nothing. A refused StopListeners never looks for listeners.
func TestEveryServiceRefusesWithoutACaller(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "ws.db"))
	take(t, st, taskA, time.Now())
	folder := t.TempDir()
	const remove = "agents can't remove a whole task, or its last worktree: it deletes the task its agents work in; ask the user"
	for _, c := range []struct {
		name string
		call func(context.Context) error
	}{
		{"FreeIn", func(ctx context.Context) error { return FreeIn(ctx, st.DB, taskA) }},
		{"StopListeners", func(ctx context.Context) error { return StopListeners(ctx, taskA, 0, "A", []string{folder}) }},
	} {
		if err := c.call(context.Background()); !errors.Is(err, check.ErrNoCaller) {
			t.Errorf("%s with no caller = %v, want ErrNoCaller", c.name, err)
		}
		if err := c.call(asAgentOfA); err == nil || err.Error() != remove {
			t.Errorf("%s as A's agent = %v, want %q", c.name, err, remove)
		}
	}
	if n, err := Number(st.DB, taskA); err != nil || n != 1 {
		t.Errorf("A's number = %d, %v; want its block kept", n, err)
	}
	if err := FreeIn(asUser, st.DB, taskA); err != nil {
		t.Fatal(err)
	}
	if n, err := Number(st.DB, taskA); err != nil || n != 0 {
		t.Errorf("A's number = %d, %v; want its block freed", n, err)
	}
}

func TestListenersToStopOnlyTheTasks(t *testing.T) {
	folders := []string{"/w/tasks/feat", "/w/old/backend/feat"}
	cases := map[string]struct {
		cwds map[int]string
		want []int
	}{
		"in the task folder":               {map[int]string{10: "/w/tasks/feat"}, []int{10}},
		"below the task folder":            {map[int]string{10: "/w/tasks/feat/backend/web"}, []int{10}},
		"in an old-layout worktree":        {map[int]string{10: "/w/old/backend/feat/api"}, []int{10}},
		"in another task":                  {map[int]string{10: "/w/tasks/other"}, nil},
		"in a folder that shares a prefix": {map[int]string{10: "/w/tasks/feat2"}, nil},
		"above the task folder":            {map[int]string{10: "/w/tasks"}, nil},
		"anywhere else":                    {map[int]string{10: "/Users/me/code/app"}, nil},
		"no folder read":                   {map[int]string{10: ""}, nil},
		"some of each": {
			map[int]string{30: "/w/tasks/feat/x", 10: "/elsewhere", 20: "/w/tasks/feat"},
			[]int{20, 30},
		},
	}
	for name, c := range cases {
		if got := listenersToStop(c.cwds, folders); !slices.Equal(got, c.want) {
			t.Errorf("%s: listenersToStop(%v) = %v, want %v", name, c.cwds, got, c.want)
		}
	}
}

func TestListenersToStopIgnoresEmptyAndRootFolders(t *testing.T) {
	cwds := map[int]string{10: "/Users/me/code/app", 20: "/"}
	for _, folders := range [][]string{nil, {""}, {"/"}} {
		if got := listenersToStop(cwds, folders); got != nil {
			t.Errorf("folders %q: stops %v, want none", folders, got)
		}
	}
}

// A listener's folder comes from lsof, which gives the real path, while the
// task's folder may be recorded through a symlink, as /tmp is on macOS.
func TestListenersToStopResolvesSymlinks(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "real")
	if err := os.MkdirAll(filepath.Join(real, "feat", "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	cwds := map[int]string{10: filepath.Join(real, "feat", "web"), 20: filepath.Join(link, "feat"), 30: real}
	if got := listenersToStop(cwds, []string{filepath.Join(link, "feat")}); !slices.Equal(got, []int{10, 20}) {
		t.Errorf("folder through a link: stops %v, want [10 20]", got)
	}
	if got := listenersToStop(cwds, []string{filepath.Join(real, "feat")}); !slices.Equal(got, []int{10, 20}) {
		t.Errorf("real folder: stops %v, want [10 20]", got)
	}
}

// A task with no number has no block: StopListeners looks for nothing,
// so it never meets what listens on the first block, 20000–20009.
func TestStopListenersWithNoNumberLooksForNothing(t *testing.T) {
	looked := false
	defer func(f func(int) ([]byte, error)) { listening = f }(listening)
	listening = func(int) ([]byte, error) { looked = true; return nil, nil }
	for _, n := range []int{0, -1} {
		if err := StopListeners(asUser, taskA, n, "A", []string{t.TempDir()}); err != nil {
			t.Errorf("StopListeners(number %d) = %v, want nil", n, err)
		}
	}
	if looked {
		t.Error("StopListeners looked for listeners for a task with no number")
	}
}

// A real process's folder, as lsof reads it, is one listenersToStop
// matches: this test's own process, which runs in a worktree for the
// while. Once remove has moved the worktree into the trash, the process
// runs in the trash entry, as lsof reads it: only the entry matches it,
// not the worktree's old path nor the task's folder.
func TestListenersToStopMatchesAProcessAsLsofSeesIt(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(dir, "tasks", "X")
	wt := filepath.Join(folder, "backend")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(wt)
	pid := os.Getpid()
	cwds := func() map[int]string {
		t.Helper()
		out, err := process.Cwds([]string{strconv.Itoa(pid)})
		if err != nil && strings.Contains(err.Error(), "executable file not found") {
			t.Skip("no lsof")
		}
		if err != nil {
			t.Fatalf("lsof: %v", err)
		}
		return process.ParseCwds(out)
	}

	if got := listenersToStop(cwds(), []string{folder, wt}); !slices.Equal(got, []int{pid}) {
		t.Errorf("in the worktree: listenersToStop = %v, want [%d]", got, pid)
	}
	entry := filepath.Join(dir, "tasks", ".trash", "backend-X-20261211-090000")
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(wt, entry); err != nil {
		t.Fatal(err)
	}
	if got := listenersToStop(cwds(), []string{folder, wt}); got != nil {
		t.Errorf("in the trash, by the old paths: listenersToStop = %v, want none", got)
	}
	if got := listenersToStop(cwds(), []string{folder, wt, entry}); !slices.Equal(got, []int{pid}) {
		t.Errorf("in the trash, by its entry: listenersToStop = %v, want [%d]", got, pid)
	}
}
