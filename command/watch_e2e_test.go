package command

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// These tests watch a wispd's tasks (GET /v1/watch) end to end: a
// testDaemon's or a sandbox's wispd, each with manual chores, which turn
// the task watch's timer off too, so only a poke delivers a change. The
// one test of the timer turns it back on.

// watchFrames opens GET /v1/watch on socket and gives its frames as they
// come; the channel closes at the stream's end, and the stream at the
// test's.
func watchFrames(t *testing.T, socket string) <-chan wire.WatchFrame {
	t.Helper()
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}}
	req, err := http.NewRequest(http.MethodGet, "http://wispd"+wire.PathWatch, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(wire.HeaderBuild, wire.ThisBuild())
	req.Header.Set(wire.HeaderAPI, strconv.Itoa(wire.API))
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/watch: %d", resp.StatusCode)
	}
	out := make(chan wire.WatchFrame, 64)
	go func() {
		defer close(out)
		dec := json.NewDecoder(resp.Body)
		for {
			var f wire.WatchFrame
			if dec.Decode(&f) != nil {
				return
			}
			out <- f
		}
	}()
	return out
}

// nextWatchFrame is the next frame within 5 s, skipping heartbeats; ok is
// false when the stream ended first.
func nextWatchFrame(t *testing.T, fs <-chan wire.WatchFrame) (wire.WatchFrame, bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case f, open := <-fs:
			if !open {
				return wire.WatchFrame{}, false
			}
			if f.Snapshot == nil && f.Change == nil && f.StartOver == "" && f.Stopping == "" {
				continue // a heartbeat
			}
			return f, true
		case <-deadline:
			t.Fatal("no frame within 5 s")
			return wire.WatchFrame{}, false
		}
	}
}

// frameWhere waits until within for a frame that ok accepts, and fails
// the test on a stream that ends first.
func frameWhere(t *testing.T, fs <-chan wire.WatchFrame, within time.Duration, what string, ok func(wire.WatchFrame) bool) wire.WatchFrame {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case f, open := <-fs:
			if !open {
				t.Fatalf("the watch ended before %s", what)
			}
			if ok(f) {
				return f
			}
		case <-deadline:
			t.Fatalf("no frame within %v: %s", within, what)
		}
	}
}

// firstSnapshot is the watch's snapshot, its first frame bar heartbeats.
func firstSnapshot(t *testing.T, fs <-chan wire.WatchFrame) wire.WatchFrame {
	t.Helper()
	f, ok := nextWatchFrame(t, fs)
	if !ok || f.Snapshot == nil {
		t.Fatalf("the watch's first frame is %+v, want a snapshot", f)
	}
	return f
}

// changed says whether f is a change with a row of the task called name
// that row accepts.
func changed(f wire.WatchFrame, name string, row func(wire.Task) bool) bool {
	if f.Change == nil {
		return false
	}
	return slices.ContainsFunc(f.Change.Tasks, func(t wire.Task) bool { return t.Name == name && row(t) })
}

// taskIn is the row of the task called name in a snapshot.
func taskIn(t *testing.T, snap *wire.WatchState, name string) wire.Task {
	t.Helper()
	for _, x := range snap.Tasks {
		if x.Name == name {
			return x
		}
	}
	t.Fatalf("the snapshot has no task %s", name)
	return wire.Task{}
}

// wisp about writes the outcome and wakes wispd, which pokes the watch:
// the next frame is a change of that task alone, with no timer to bring
// it (Decision 24).
func TestAnOutcomeChangeReachesThePickerWithoutATimer(t *testing.T) {
	home := t.TempDir()
	w := testDaemonIn(t, home)
	st, err := sqlite.OpenCurrent(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	for name, repo := range map[string]string{"a": "backend", "b": "frontend"} {
		dir := filepath.Join(home, ".wisp", "tasks", name) // under tasks_dir: not the old layout
		wt := &task.Worktree{Name: name, Repo: "github.com/acme/" + repo, RepoName: repo, Path: filepath.Join(dir, repo)}
		if err := recordAdd(st, wt, dir, actor.Actor{Kind: actor.User}, ""); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	fs := watchFrames(t, w.Socket)
	if snap := firstSnapshot(t, fs).Snapshot; len(snap.Tasks) != 2 {
		t.Fatalf("the snapshot has %d tasks, want a and b", len(snap.Tasks))
	}

	if err := RunAbout([]string{"a", "ship the importer"}); err != nil {
		t.Fatal(err)
	}
	f, ok := nextWatchFrame(t, fs)
	if !ok || f.Change == nil || len(f.Change.Tasks) != 1 || f.Change.Tasks[0].Name != "a" || f.Change.Tasks[0].Outcome != "ship the importer" ||
		len(f.Change.Gone) != 0 || len(f.Change.Order) != 2 {
		t.Errorf("after wisp about, the next frame is %+v, want a change of a alone, with its outcome", f)
	}
}

// A hook's status reaches the watch: a UserPromptSubmit in the task's
// agent pane gives a change whose row has that agent working.
func TestAHookReachesTheWatch(t *testing.T) {
	s, pane := titleSandbox(t, "")
	fs := watchFrames(t, s.socket())
	firstSnapshot(t, fs)

	s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`)
	frameWhere(t, fs, 5*time.Second, "a change with feat's agent working", func(f wire.WatchFrame) bool {
		return changed(f, "feat", func(x wire.Task) bool {
			return slices.ContainsFunc(x.Agents, func(a wire.TaskAgent) bool { return a.TmuxPane == pane && a.Status == "working" })
		})
	})
}

// A setup that fails raises setup.failed; the status/setup consumer's
// pass sets its window needs you, and that pass pokes the watch
// (AfterHandled). The change may come with the setup's end's own wake
// (F14); the consumer's test pins AfterHandled.
func TestAFailedSetupsNeedsYouReachesTheWatch(t *testing.T) {
	s := newSandbox(t, "setup = [\"while [ ! -e \\\"$HOME/go\\\" ]; do sleep 0.05; done; exit 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	fs := watchFrames(t, s.socket())
	firstSnapshot(t, fs)

	s.write("go", "")
	frameWhere(t, fs, 10*time.Second, "a change with feat's setup window needing you", func(f wire.WatchFrame) bool {
		return changed(f, "feat", func(x wire.Task) bool {
			return slices.ContainsFunc(x.Agents, func(a wire.TaskAgent) bool { return a.Harness == "setup" && a.Status == "needs_you" })
		})
	})
}

// A window opened with tmux reaches the watch through POST /v1/snapshot,
// which tmux's window hooks send (wisp snapshot).
func TestANewWindowReachesTheWatch(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	fs := watchFrames(t, s.socket())
	firstSnapshot(t, fs)

	s.tmux("new-window", "-d", "-t", "=feat:", "-n", "extra")
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	frameWhere(t, fs, 5*time.Second, "a change with feat's new window", func(f wire.WatchFrame) bool {
		return changed(f, "feat", func(x wire.Task) bool {
			return slices.ContainsFunc(x.Windows, func(w wire.TaskWindow) bool { return w.Name == "extra" })
		})
	})
}

// A session killed with tmux pokes nothing: the task watch's timer, every
// 2 s while anyone watches, finds it. The status chore stays off, and
// with manual chores nothing else reads (F1, F7).
func TestAKilledSessionShowsWithinTheTimer(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.restartWispd("WISP_TEST_WATCH_TASK_EVERY=2s")
	fs := watchFrames(t, s.socket())
	if !taskIn(t, firstSnapshot(t, fs).Snapshot, "feat").Live {
		t.Fatal("feat isn't live in the snapshot")
	}

	s.tmux("kill-session", "-t", "=feat")
	frameWhere(t, fs, 5*time.Second, "a change with feat no longer live", func(f wire.WatchFrame) bool {
		return changed(f, "feat", func(x wire.Task) bool { return !x.Live })
	})
}

// POST /v1/restart ends the watch with a stopping frame; the next wispd's
// watch has a new epoch, its seq from 0.
func TestARestartSaysStoppingThenANewEpoch(t *testing.T) {
	s := newSandbox(t, "")
	s.startWispd()
	fs := watchFrames(t, s.socket())
	first := firstSnapshot(t, fs)

	if err := client.New(s.socket()).Do(context.Background(), client.CommandBudget, http.MethodPost, wire.PathRestart, nil, nil); err != nil {
		t.Fatal(err)
	}
	var last wire.WatchFrame
	for {
		f, ok := nextWatchFrame(t, fs)
		if !ok {
			break
		}
		last = f
	}
	if last.Stopping == "" || last.Epoch != first.Epoch {
		t.Errorf("the stream's last frame is %+v, want a stopping frame of epoch %s", last, first.Epoch)
	}

	s.restartWispd()
	again := firstSnapshot(t, watchFrames(t, s.socket()))
	if again.Epoch == first.Epoch || again.Seq != 0 || len(again.Epoch) != 16 {
		t.Errorf("the new wispd's snapshot has epoch %q seq %d, want a new epoch (not %q) and seq 0", again.Epoch, again.Seq, first.Epoch)
	}
}
