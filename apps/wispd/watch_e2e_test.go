package wispd

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wisp/apps/wispd/internal/api"
	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/client/spool"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-events/consumer"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// These tests watch an in-process wispd's tasks (GET /v1/watch). The
// task watch is named for the tasks: watch.go beside this file is the
// executable's watch. None runs the hub's timer (WatchTaskEvery is 0),
// so only a poke delivers a change.

// frameThat waits up to 5 s for a frame that ok accepts, and fails the
// test on a stream that ends first.
func frameThat(t *testing.T, fs <-chan wire.WatchFrame, what string, ok func(wire.WatchFrame) bool) wire.WatchFrame {
	t.Helper()
	deadline := time.After(5 * time.Second)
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
			t.Fatalf("no frame within 5 s: %s", what)
		}
	}
}

func snapshotOf(t *testing.T, fs <-chan wire.WatchFrame) *wire.WatchState {
	t.Helper()
	return frameThat(t, fs, "a snapshot", func(f wire.WatchFrame) bool { return f.Snapshot != nil }).Snapshot
}

// hasTask says whether a change brings a row of the task called name.
func hasTask(name string) func(wire.WatchFrame) bool {
	return func(f wire.WatchFrame) bool {
		if f.Change == nil {
			return false
		}
		for _, t := range f.Change.Tasks {
			if t.Name == name {
				return true
			}
		}
		return false
	}
}

// addTask records task name with one worktree of acme/backend in p's
// store, its folder under home.
func addTask(p client.Paths, home, name string) error {
	st, err := sqlite.OpenCurrent(p.DB)
	if err != nil {
		return err
	}
	defer st.Close()
	folder := filepath.Join(home, "tasks", name)
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	w := &task.Worktree{Name: name, Repo: "github.com/acme/backend", RepoName: "backend", Path: filepath.Join(folder, "backend"), CreatedAt: at}
	return tasktest.Add(st, w, folder)
}

// The watch's snapshot is GET /v1/tasks at the same clock, row for row.
func TestTheWatchSnapshotIsWhatTasksReads(t *testing.T) {
	p := clienttest.Paths(t)
	opts := options(t, p)
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	opts.Now = func() time.Time { return at }
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	for _, name := range []string{"feat-x", "feat-y"} {
		if err := addTask(p, opts.Home, name); err != nil {
			t.Fatal(err)
		}
	}
	start(t, opts)

	snap := snapshotOf(t, clienttest.WatchFrames(t, p.Socket, "b-test"))
	tasks, err := client.New(p.Socket, client.WithBuild("b-test")).Tasks(context.Background(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(snap.Tasks)
	want, _ := json.Marshal(tasks.Tasks)
	if len(tasks.Tasks) != 2 || !bytes.Equal(got, want) {
		t.Errorf("the snapshot's tasks\n%s\nGET /v1/tasks\n%s", got, want)
	}
}

// The watch's snapshot is what view.Assemble makes of the store at
// wispd's clock: a task last used 40 days before that clock is dormant
// there, and at no real one.
func TestTheWatchSnapshotIsWhatAssembleMakesAtWispdsClock(t *testing.T) {
	p := clienttest.Paths(t)
	opts := options(t, p)
	at := time.Date(2030, 6, 1, 10, 0, 0, 0, time.UTC) // after any real clock running this
	opts.Now = func() time.Time { return at }
	tasksDir := filepath.Join(opts.Home, "tasks")
	writeConfig(t, opts.ConfigPath, fmt.Sprintf("tasks_dir = %q\n", tasksDir))
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, name := range []string{"feat-x", "feat-y"} {
		if err := addTask(p, opts.Home, name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB.Exec("UPDATE worktree SET last_activity_at = ? WHERE name = 'feat-x'", sqlite.Stamp(at.AddDate(0, 0, -40))); err != nil {
		t.Fatal(err)
	}
	start(t, opts)

	snap := snapshotOf(t, clienttest.WatchFrames(t, p.Socket, "b-test"))
	f, err := view.New(st, tasksDir).Gather(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []wire.Task{}
	for _, it := range view.Assemble(f, at) {
		want = append(want, api.TaskOf(it))
	}
	got, _ := json.Marshal(snap.Tasks)
	wantJSON, _ := json.Marshal(want)
	if len(want) != 2 || !bytes.Equal(got, wantJSON) {
		t.Errorf("the snapshot's tasks\n%s\nview.Assemble at wispd's clock\n%s", got, wantJSON)
	}
	for _, task := range snap.Tasks {
		if task.Name == "feat-x" && !task.Dormant {
			t.Errorf("feat-x isn't dormant at wispd's clock: %+v", task)
		}
	}
}

// A config.toml that doesn't decode reaches the watch as the reload's
// error, as wisp doctor reports it; once fixed, a change clears it.
func TestABadConfigReachesTheWatch(t *testing.T) {
	p := clienttest.Paths(t)
	opts := options(t, p)
	opts.ConfigEvery = tick
	start(t, opts)
	fs := clienttest.WatchFrames(t, p.Socket, "b-test")
	if snap := snapshotOf(t, fs); snap.Config != "" {
		t.Fatalf("the snapshot's config error is %q, want none", snap.Config)
	}

	writeConfig(t, opts.ConfigPath, "tasks_dir = [\n")
	f := frameThat(t, fs, "a change with the config's error", func(f wire.WatchFrame) bool {
		return f.Change != nil && f.Change.Config != nil && *f.Change.Config != ""
	})
	var doc wire.Doctor
	if err := client.New(p.Socket, client.WithBuild("b-test")).Do(context.Background(), 5*time.Second, http.MethodGet, wire.PathDoctor, nil, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Config == nil || *f.Change.Config != doc.Config.Error {
		t.Errorf("the change's config error is %q; wisp doctor's is %+v", *f.Change.Config, doc.Config)
	}

	writeConfig(t, opts.ConfigPath, "# fixed\n")
	frameThat(t, fs, "a change clearing the config's error", func(f wire.WatchFrame) bool {
		return f.Change != nil && f.Change.Config != nil && *f.Change.Config == ""
	})
}

// writeConfig writes a new config.toml at path and renames it into place:
// a new inode, so the config chore reads it again whatever its mtime.
func writeConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".new", []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}

// wisp import's tasks reach the watch (F10).
func TestAnImportReachesTheWatch(t *testing.T) {
	p := clienttest.Paths(t)
	opts := options(t, p)
	opts.LegacyDir = filepath.Join(opts.Home, "records")
	opts.ManualChores = true
	start(t, opts)
	fs := clienttest.WatchFrames(t, p.Socket, "b-test")
	snapshotOf(t, fs)

	// After wispd started, which imports what it finds there as it starts.
	if err := os.MkdirAll(opts.LegacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(opts.Home, "old", "backend", "a")
	record := `{"name":"a","repo":"github.com/acme/backend","repo_name":"backend","worktree_path":"` + gone + `","created_at":"2026-07-20T19:39:50Z"}`
	if err := os.WriteFile(filepath.Join(opts.LegacyDir, "a.json"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	var said wire.Said
	if err := client.New(p.Socket, client.WithBuild("b-test")).Do(context.Background(), 5*time.Second, http.MethodPost, wire.PathImport, wire.Import{}, &said); err != nil {
		t.Fatal(err)
	}
	frameThat(t, fs, "a change with the imported task", hasTask("backend/a"))
}

// What the spool's drain applies reaches the watch, whatever applies it
// (F10): here an Apply that records a task.
func TestADrainReachesTheWatch(t *testing.T) {
	p := clienttest.Paths(t)
	opts := options(t, p)
	opts.ManualChores = true
	opts.Apply = func(context.Context, []wire.HookEnvelope) error { return addTask(p, opts.Home, "feat-x") }
	start(t, opts)
	fs := clienttest.WatchFrames(t, p.Socket, "b-test")
	snapshotOf(t, fs)

	s, err := spool.Open(p.Spool)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(envelope(t)); err != nil {
		t.Fatal(err)
	}
	frameThat(t, fs, "a change with the drained task", hasTask("feat-x"))
}

// typeOutcome is the event TestAConsumersPassReachesTheWatch's consumer
// handles: it sets the task named in its payload's outcome.
const typeOutcome = "wispd-test.outcome"

type outcomeEvent struct {
	Task string `json:"task"`
}

func init() {
	eventlog.Register(typeOutcome, func(p json.RawMessage) string {
		var x outcomeEvent
		_ = json.Unmarshal(p, &x)
		return x.Task
	})
}

// A consumer's pass that handled an event pokes the watch, with nothing
// else to (AfterHandled, F14): the event is written straight to the log,
// which wakes nobody, and the dispatcher finds it on its timer.
func TestAConsumersPassReachesTheWatch(t *testing.T) {
	p := clienttest.Paths(t)
	opts := options(t, p)
	opts.DispatchEvery = tick
	opts.Consumers = []consumer.Consumer{{Name: "wispd-test/outcome", Types: []string{typeOutcome},
		Handle: func(ctx context.Context, tx sqlite.Tx, e eventlog.Envelope) error {
			var x outcomeEvent
			if err := json.Unmarshal(e.Payload, &x); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `UPDATE task SET about = 'ship it' WHERE name = ?`, x.Task)
			return err
		}}}
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := addTask(p, opts.Home, "feat-x"); err != nil {
		t.Fatal(err)
	}
	start(t, opts)
	fs := clienttest.WatchFrames(t, p.Socket, "b-test")
	snapshotOf(t, fs)

	st, err = sqlite.OpenCurrent(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := eventlog.Append(st.DB, typeOutcome, outcomeEvent{Task: "feat-x"}, eventlog.Source{Kind: "user"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	frameThat(t, fs, "a change with feat-x's outcome", func(f wire.WatchFrame) bool {
		return f.Change != nil && len(f.Change.Tasks) == 1 && f.Change.Tasks[0].Name == "feat-x" && f.Change.Tasks[0].Outcome == "ship it"
	})
}

// An epoch is 16 hex characters, new each time.
func TestAnEpochIsSixteenHexCharacters(t *testing.T) {
	a, b := newEpoch(), newEpoch()
	if _, err := hex.DecodeString(a); err != nil || len(a) != 16 || a == b {
		t.Errorf("epochs %q and %q, want 16 hex characters each, unlike", a, b)
	}
}
