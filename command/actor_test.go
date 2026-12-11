package command

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
	"wisp/lib/gateway/tmux"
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
	if err := addRecords(st, w, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Fatal(err)
	}
	if err := pane.Register(st, pane.Pane{ID: pane.ID(fakePane(1)), SessionID: w.TaskID.Qid(), TmuxPane: "%5"}); err != nil {
		t.Fatal(err)
	}
	return st
}

// fakeTags stands in for tmux: tmux pane → its @ws_pane, and tmux pane →
// its session's @ws_session.
func fakeTags(t *testing.T, panes, sessions map[string]string) {
	t.Helper()
	old := wsTagsOf
	wsTagsOf = func(tmuxPane string) (string, string) { return panes[tmuxPane], sessions[tmuxPane] }
	t.Cleanup(func() { wsTagsOf = old })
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
	fakeTags(t, map[string]string{"%5": fakePane(1), "%7": displayOf(fakePane(1))},
		map[string]string{"%5": other, "%7": displayOf(other)})
	// The user's pane is $TMUX_PANE's: listing panes would fail.
	fakeProcesses(t, nil, errors.New("tmux listed panes for the user"))
	for _, c := range []struct {
		name, tmuxPane string
		want           actor.Actor
	}{
		{"you in a wisp pane", "%5", actor.Actor{Kind: "user", Task: "other", TaskID: other, Pane: fakePane(1)}},
		{"you outside tmux", "", actor.Actor{Kind: "user"}},
		{"a pane outside wisp", "%9", actor.Actor{Kind: "user"}},
		{"a pane tagged before migration 16", "%7", actor.Actor{Kind: "user", Task: "other", TaskID: other, Pane: fakePane(1)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("CLAUDECODE", "")
			t.Setenv("TMUX_PANE", c.tmuxPane)
			if got := currentActor(st); !reflect.DeepEqual(got, c.want) {
				t.Errorf("currentActor() = %+v, want %+v", got, c.want)
			}
		})
	}
}

// actingPID is the pane PID this test process runs under in fakeProcesses.
const actingPID = 100

// fakeProcesses stands in for ps and tmux: this process's parent is
// actingPID, and tmux lists panes, or fails with err. It forgets the agent
// actor read before and after.
func fakeProcesses(t *testing.T, panes []tmux.Pane, err error) {
	t.Helper()
	oldParents, oldPanes := readProcessParents, listPanes
	readProcessParents = func() (map[int]int, error) {
		return map[int]int{os.Getpid(): actingPID, actingPID: 1}, nil
	}
	listPanes = func() ([]tmux.Pane, error) { return panes, err }
	forgetAgentActor()
	t.Cleanup(func() { readProcessParents, listPanes = oldParents, oldPanes; forgetAgentActor() })
}

// An agent's task, pane and scope come from the pane its process runs
// under; $TMUX_PANE, which names another pane, plays no part.
func TestAnAgentsActorComesFromItsProcessesPane(t *testing.T) {
	st := actorStore(t)
	other := taskNamed(t, st, "other")
	var worktree string
	if err := st.DB.QueryRow(`SELECT worktree_id FROM task_member WHERE task_id = ?`, other).Scan(&worktree); err != nil {
		t.Fatal(err)
	}
	scope := actor.Scope{Tasks: []string{other}, Worktrees: []string{worktree}}
	// $TMUX_PANE's pane is other's, with its tags, in every case.
	fakeTags(t, map[string]string{"%5": fakePane(1)}, map[string]string{"%5": other})
	acting := func(id, wsPane, wsSession string) []tmux.Pane {
		return []tmux.Pane{{ID: "%5", PID: 200, WsPane: fakePane(1), WsSession: other}, {ID: id, PID: actingPID, WsPane: wsPane, WsSession: wsSession}}
	}
	for _, c := range []struct {
		name  string
		panes []tmux.Pane
		err   error
		want  actor.Actor
	}{
		{"an agent in a wisp pane", acting("%6", fakePane(1), other), nil,
			actor.Actor{Kind: "agent", Task: "other", TaskID: other, Pane: fakePane(1), Scope: scope}},
		{"an agent outside tmux", nil, tmux.ErrNoServer, actor.Actor{Kind: "agent"}},
		{"tmux failing", nil, errors.New("tmux list-panes: exit 1"), actor.Actor{Kind: "agent"}},
		{"an agent outside any pane", acting("%6", fakePane(1), other)[:1], nil, actor.Actor{Kind: "agent"}},
		{"a pane outside wisp", acting("%9", "", ""), nil, actor.Actor{Kind: "agent"}},
		{"a tagged pane with no record", acting("%6", fakePane(2), other), nil,
			actor.Actor{Kind: "agent", Task: "other", TaskID: other, Pane: fakePane(2), Scope: scope}},
		{"a pane wisp never tagged", acting("%8", "", other), nil,
			actor.Actor{Kind: "agent", Task: "other", TaskID: other, Scope: scope}},
		{"a pane tagged before migration 16", acting("%7", displayOf(fakePane(1)), displayOf(other)), nil,
			actor.Actor{Kind: "agent", Task: "other", TaskID: other, Pane: fakePane(1), Scope: scope}},
		// Its task's row is gone, so it has no task and no scope, and its
		// new task gets no parent rather than being refused.
		{"a session whose task is gone", acting("%10", "", fakeTask(9)), nil, actor.Actor{Kind: "agent"}},
		{"a pane in a session whose task is gone", acting("%11", fakePane(1), fakeTask(9)), nil,
			actor.Actor{Kind: "agent", Pane: fakePane(1)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			fakeProcesses(t, c.panes, c.err)
			t.Setenv("CLAUDECODE", "1")
			t.Setenv("TMUX_PANE", "%5")
			if got := currentActor(st); !reflect.DeepEqual(got, c.want) {
				t.Errorf("currentActor() = %+v, want %+v", got, c.want)
			}
		})
	}
}

// An agent's actor is read once per process, even when the command opens
// the store again (remove opens one per worktree): one ps and one tmux
// list-panes per command.
func TestAnAgentsActorIsReadOnce(t *testing.T) {
	st := actorStore(t)
	other := taskNamed(t, st, "other")
	again, err := sqlite.Open(st.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	fakeProcesses(t, []tmux.Pane{{ID: "%5", PID: actingPID, WsPane: fakePane(1), WsSession: other}}, nil)
	lists := 0
	listed := listPanes
	listPanes = func() ([]tmux.Pane, error) { lists++; return listed() }
	t.Setenv("CLAUDECODE", "1")
	first := currentActor(st)
	if second := currentActor(again); !reflect.DeepEqual(first, second) || first.TaskID != other {
		t.Errorf("currentActor() = %+v, then %+v; want other's twice", first, second)
	}
	if lists != 1 {
		t.Errorf("tmux listed panes %d times, want once", lists)
	}
}

// When ps fails the agent has no pane, task or scope, and hook.log says
// why.
func TestAnAgentWhosePsFailsActsFromNoPane(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	st := actorStore(t)
	other := taskNamed(t, st, "other")
	fakeProcesses(t, []tmux.Pane{{ID: "%5", PID: actingPID, WsPane: fakePane(1), WsSession: other}}, nil)
	readProcessParents = func() (map[int]int, error) { return nil, errors.New("ps: exit status 1") }
	t.Setenv("CLAUDECODE", "1")
	if got, want := currentActor(st), (actor.Actor{Kind: "agent"}); !reflect.DeepEqual(got, want) {
		t.Errorf("currentActor() = %+v, want %+v", got, want)
	}
	b, err := os.ReadFile(hookLog())
	if err != nil || !strings.Contains(string(b), "reading this process's parents: ps: exit status 1") {
		t.Errorf("hook.log = %q (%v), want it to say ps failed", b, err)
	}
}

func TestProcessParentsFailsWhenPsListsNone(t *testing.T) {
	if _, err := parseProcessParents(""); err == nil {
		t.Error("an empty ps listing: got no error")
	}
	got, err := parseProcessParents("  1     0\n 42     1\n")
	if err != nil || !reflect.DeepEqual(got, map[int]int{1: 0, 42: 1}) {
		t.Errorf("parseProcessParents = %v, %v; want 1→0 and 42→1", got, err)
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
	fakeTags(t, map[string]string{"%5": fakePane(1)}, map[string]string{"%5": other})
	t.Setenv("CLAUDECODE", "")
	t.Setenv("TMUX_PANE", "%5")
	if got, want := currentActor(st), (actor.Actor{Kind: "user", Task: "other-session", TaskID: other, Pane: fakePane(1)}); !reflect.DeepEqual(got, want) {
		t.Errorf("currentActor() = %+v, want %+v", got, want)
	}
}

func TestActingPaneIsTheNearestPaneAncestor(t *testing.T) {
	chain := map[int]int{500: 400, 400: 300, 300: 1}
	p3, p4 := tmux.Pane{ID: "%3", PID: 300}, tmux.Pane{ID: "%4", PID: 400}
	for _, c := range []struct {
		name    string
		self    int
		parents map[int]int
		panes   []tmux.Pane
		want    string // "" for none
	}{
		{"a process under two panes", 500, chain, []tmux.Pane{p3, p4}, "%4"},
		{"a pane's own process", 400, chain, []tmux.Pane{p3, p4}, "%4"},
		{"one pane up the chain", 500, chain, []tmux.Pane{p3}, "%3"},
		{"no pane on the chain", 500, chain, []tmux.Pane{{ID: "%9", PID: 900}}, ""},
		{"a process its own parent", 500, map[int]int{500: 500}, []tmux.Pane{p3, p4}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := actingPane(c.self, c.parents, c.panes)
			if want := c.want != ""; ok != want || got.ID != c.want {
				t.Errorf("actingPane(%d) = %q, %v; want %q, %v", c.self, got.ID, ok, c.want, want)
			}
		})
	}
}

// TestMain points tmux at a socket where no server runs, so a test that
// runs tmux in this process never reaches the developer's server.
func TestInProcessTmuxReachesNoServer(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	if _, err := tmux.ListPanes(); !errors.Is(err, tmux.ErrNoServer) {
		t.Errorf("tmux list-panes: %v, want no server", err)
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
	if want := (actor.Actor{Kind: "user"}); !reflect.DeepEqual(created[0].Actor, want) {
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
	s := newSandbox(t, agentShell)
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
	if out, err := s.asAgentIn(pane, s.path("src/frontend"), nil, "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add feat: %v\n%s", err, out)
	}

	want := actor.Actor{Kind: "agent", Task: "other", Pane: wsPane}
	for _, kind := range []string{eventlog.TaskCreated, eventlog.WorktreeAdded} {
		got := s.events(kind, "feat", "")
		if len(got) != 1 || !reflect.DeepEqual(got[0].Actor, want) {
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
