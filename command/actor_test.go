package command

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// fakeTask, fakePane and fakeAgent make the ids that fixtures give rows and
// tmux tags; each n is its own id.
func fakeTask(n uint64) string  { return string(qidtest.ID[qid.Task](n)) }
func fakePane(n uint64) string  { return string(qidtest.ID[qid.Pane](n)) }
func fakeAgent(n uint64) string { return string(qidtest.ID[qid.Agent](n)) }

// displayOf is a fake id's display id, for a row a test writes itself.
func displayOf(id string) string { return qid.Qid(id).DisplayID() }

// actorStore is a store holding task other, with pane p1 (tmux %5) in it.
func actorStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	folder := filepath.Join(t.TempDir(), "other")
	w := &task.Worktree{Name: "other", Repo: "github.com/acme/backend", RepoName: "backend",
		Path: filepath.Join(folder, "backend"), CreatedAt: time.Now()}
	if err := addRecords(st, w, folder, actor.Actor{Kind: actor.User}); err != nil {
		t.Fatal(err)
	}
	if err := pane.Register(st, pane.Pane{ID: pane.ID(fakePane(1)), SessionID: w.TaskID.Qid(), TmuxPane: "%5"}); err != nil {
		t.Fatal(err)
	}
	return st
}

// fakePaneTags stands in for tmux: tmux pane → its @ws_pane.
func fakePaneTags(t *testing.T, tags map[string]string) {
	t.Helper()
	old := wsPaneOf
	wsPaneOf = func(tmuxPane string) string { return tags[tmuxPane] }
	t.Cleanup(func() { wsPaneOf = old })
}

// fakeSessionTags stands in for tmux: tmux pane → its session's
// @ws_session.
func fakeSessionTags(t *testing.T, tags map[string]string) {
	t.Helper()
	old := wsSessionOf
	wsSessionOf = func(tmuxPane string) string { return tags[tmuxPane] }
	t.Cleanup(func() { wsSessionOf = old })
}

// taskNamed is the id of the task called name.
func taskNamed(t *testing.T, st *sqlite.Store, name string) string {
	t.Helper()
	var id string
	if err := st.DB.QueryRow(`SELECT id FROM task WHERE name = ?`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCurrentActor(t *testing.T) {
	st := actorStore(t)
	other := taskNamed(t, st, "other")
	fakePaneTags(t, map[string]string{"%5": fakePane(1), "%6": fakePane(2), "%7": displayOf(fakePane(1)), "%11": fakePane(1)})
	fakeSessionTags(t, map[string]string{"%5": other, "%6": other, "%7": displayOf(other), "%8": other, "%10": fakeTask(9), "%11": fakeTask(9)})
	for _, c := range []struct {
		name, claudeCode, tmuxPane string
		want                       actor.Actor
	}{
		{"an agent in a wisp pane", "1", "%5", actor.Actor{Kind: "agent", Task: "other", TaskID: other, Pane: fakePane(1)}},
		{"you in a wisp pane", "", "%5", actor.Actor{Kind: "user", Task: "other", TaskID: other, Pane: fakePane(1)}},
		{"an agent outside tmux", "1", "", actor.Actor{Kind: "agent"}},
		{"you outside tmux", "", "", actor.Actor{Kind: "user"}},
		{"a pane outside wisp", "", "%9", actor.Actor{Kind: "user"}},
		{"a tagged pane with no record", "1", "%6", actor.Actor{Kind: "agent", Task: "other", TaskID: other, Pane: fakePane(2)}},
		{"a pane wisp never tagged", "1", "%8", actor.Actor{Kind: "agent", Task: "other", TaskID: other}},
		{"a pane tagged before migration 16", "", "%7", actor.Actor{Kind: "user", Task: "other", TaskID: other, Pane: fakePane(1)}},
		// Its task's row is gone, so it has no task, and its new task gets
		// no parent rather than being refused.
		{"a session whose task is gone", "1", "%10", actor.Actor{Kind: "agent"}},
		{"a pane in a session whose task is gone", "1", "%11", actor.Actor{Kind: "agent", Pane: fakePane(1)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("CLAUDECODE", c.claudeCode)
			t.Setenv("TMUX_PANE", c.tmuxPane)
			if got := currentActor(st); got != c.want {
				t.Errorf("currentActor() = %+v, want %+v", got, c.want)
			}
		})
	}
}

// The acting task is named by its session's tmux name, which can differ
// from its task's name.
func TestActorTaskIsThePanesSessionName(t *testing.T) {
	st := actorStore(t)
	other := taskNamed(t, st, "other")
	if err := session.Rename(st.DB, qid.Qid(other), "other-session"); err != nil {
		t.Fatal(err)
	}
	fakePaneTags(t, map[string]string{"%5": fakePane(1)})
	fakeSessionTags(t, map[string]string{"%5": other})
	t.Setenv("CLAUDECODE", "")
	t.Setenv("TMUX_PANE", "%5")
	if got, want := currentActor(st), (actor.Actor{Kind: "user", Task: "other-session", TaskID: other, Pane: fakePane(1)}); got != want {
		t.Errorf("currentActor() = %+v, want %+v", got, want)
	}
}

func TestIsAgent(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	if !isAgent() {
		t.Error("CLAUDECODE=1: isAgent() = false")
	}
	t.Setenv("CLAUDECODE", "")
	if isAgent() {
		t.Error("no CLAUDECODE: isAgent() = true")
	}
}

// events reads the sandbox's event log.
func (s *sandbox) events(kind, taskName, repo string) []eventlog.Event {
	s.t.Helper()
	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer st.Close()
	got, err := eventlog.Find(st.DB, kind, taskName, repo, "")
	if err != nil {
		s.t.Fatal(err)
	}
	return got
}

// wispWith runs wisp with extra environment variables.
func (s *sandbox) wispWith(env []string, dir string, args ...string) (string, error) {
	saved := s.env
	s.env = append(append([]string{}, saved...), env...)
	defer func() { s.env = saved }()
	return s.wisp(dir, args...)
}

func TestEventsOutliveTheTask(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.home, "remove", "feat"); err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, out)
	}

	created := s.events(eventlog.TaskCreated, "feat", "")
	if len(created) != 1 {
		t.Fatalf("task_created events for feat = %+v, want 1", created)
	}
	if want := (actor.Actor{Kind: "user"}); created[0].Actor != want {
		t.Errorf("actor = %+v, want %+v", created[0].Actor, want)
	}
	if created[0].TaskID == "" {
		t.Error("the event doesn't carry the task's id")
	}
	for _, kind := range []string{eventlog.WorktreeAdded, eventlog.WorktreeRemoved} {
		if got := s.events(kind, "feat", "backend"); len(got) != 1 {
			t.Errorf("%s events for feat's backend = %+v, want 1", kind, got)
		}
	}
	if got := s.events(eventlog.TaskRemoved, "feat", ""); len(got) != 1 {
		t.Errorf("task_removed events for feat = %+v, want 1", got)
	}
}

func TestAnAgentsAddIsRecordedAsTheAgents(t *testing.T) {
	s := newSandbox(t, agentAndShell)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "other", "--no-attach"); err != nil {
		t.Fatalf("wisp add other: %v\n%s", err, out)
	}
	pane := s.pane("other", "agent")
	wsPane := s.tmux("show-options", "-p", "-v", "-t", pane, "@ws_pane")
	if wsPane == "" {
		t.Fatal("other's agent pane isn't tagged")
	}

	// As other's agent would run it from its pane.
	if out, err := s.wispWith([]string{"CLAUDECODE=1", "TMUX_PANE=" + pane}, s.path("src/frontend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add feat: %v\n%s", err, out)
	}

	want := actor.Actor{Kind: "agent", Task: "other", Pane: wsPane}
	for _, kind := range []string{eventlog.TaskCreated, eventlog.WorktreeAdded} {
		got := s.events(kind, "feat", "")
		if len(got) != 1 || got[0].Actor != want {
			t.Errorf("%s events for feat = %+v, want one by %+v", kind, got, want)
		}
	}
}

func TestSetupFinishedRecordsExitAndDuration(t *testing.T) {
	s := newSandbox(t, "setup = [\"sleep 1; exit 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	var got []eventlog.Event
	s.waitFor("setup to finish", func() bool {
		got = s.events(eventlog.SetupFinished, "feat", "backend")
		return len(got) > 0
	})
	if len(got) != 1 {
		t.Fatalf("setup_finished events = %+v, want 1", got)
	}
	d := got[0].Detail
	if d["exit"] != float64(3) {
		t.Errorf("exit = %v, want 3", d["exit"])
	}
	if secs, ok := d["seconds"].(float64); !ok || secs < 1 || secs > 30 {
		t.Errorf("seconds = %v, want about 1", d["seconds"])
	}
}

func TestArchiveRenameAndResumeAreRecorded(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	for _, args := range [][]string{
		{"add", "feat", "--no-attach"},
		{"archive", "feat"},
		{"rename", "feat", "feat2"},
		{"resume", "feat2", "--no-attach"},
	} {
		if out, err := s.wisp(s.path("src/backend"), args...); err != nil {
			t.Fatalf("wisp %v: %v\n%s", args, err, out)
		}
	}

	created := s.events(eventlog.TaskCreated, "feat", "")
	if len(created) != 1 {
		t.Fatalf("task_created events = %+v, want 1", created)
	}
	id := created[0].TaskID
	for _, c := range []struct{ kind, task string }{
		{eventlog.TaskArchived, "feat"},
		{eventlog.TaskRenamed, "feat2"},
		{eventlog.TaskResumed, "feat2"},
	} {
		got := s.events(c.kind, c.task, "")
		if len(got) != 1 || got[0].TaskID != id {
			t.Errorf("%s events for %s = %+v, want one for task %s", c.kind, c.task, got, id)
		}
	}
	if got := s.events(eventlog.TaskRenamed, "", ""); len(got) == 1 && (got[0].Detail["from"] != "feat" || got[0].Detail["to"] != "feat2") {
		t.Errorf("rename detail = %v, want from feat to feat2", got[0].Detail)
	}
}

func TestRefusedRenameRecordsNoEvent(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	for _, name := range []string{"feat", "other"} {
		if out, err := s.wisp(s.path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add %s: %v\n%s", name, err, out)
		}
	}
	// Stopped, so the rename gets as far as its collision check.
	if out, err := s.wisp(s.path("src/backend"), "archive", "feat"); err != nil {
		t.Fatalf("wisp archive feat: %v\n%s", err, out)
	}
	out, err := s.wisp(s.path("src/backend"), "rename", "feat", "other")
	if err == nil {
		t.Fatalf("wisp rename feat other succeeded, want a refusal\n%s", out)
	}
	if !strings.Contains(out, "can't rename") {
		t.Fatalf("wisp rename feat other: %q, want the collision refusal", out)
	}
	if got := s.events(eventlog.TaskRenamed, "", ""); len(got) != 0 {
		t.Errorf("task.renamed events after a refused rename = %+v, want none", got)
	}
}
