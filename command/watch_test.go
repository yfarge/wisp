package command

import (
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/client/clienttest"
	"wisp/lib/common/actor"
	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
	"wisp/lib/wire"
)

// wisp about writes the outcome and wakes wispd, which pokes the watch:
// the next frame is a change of that task alone, with no timer to bring
// it (Decision 24).
func TestAnOutcomeChangeReachesThePickerWithoutATimer(t *testing.T) {
	home := t.TempDir()
	w := testkit.DaemonIn(t, home)
	st, err := sqlite.OpenCurrent(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	for name, repo := range map[string]string{"a": "backend", "b": "frontend"} {
		dir := filepath.Join(home, ".wisp", "tasks", name) // under tasks_dir: not the old layout
		wt := &task.Worktree{Name: name, Repo: "github.com/acme/" + repo, RepoName: repo, Path: filepath.Join(dir, repo)}
		if err := addtest.Record(st, wt, dir, actor.Actor{Kind: actor.User}, ""); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	fs := clienttest.WatchFrames(t, w.Socket, wire.ThisBuild())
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

// firstSnapshot is the watch's snapshot, its first frame bar heartbeats.
func firstSnapshot(t *testing.T, fs <-chan wire.WatchFrame) wire.WatchFrame {
	t.Helper()
	f, ok := nextWatchFrame(t, fs)
	if !ok || f.Snapshot == nil {
		t.Fatalf("the watch's first frame is %+v, want a snapshot", f)
	}
	return f
}
