package e2e

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/testkit"
)

// TestMain points tmux at a socket where no server runs, so a test that
// runs tmux in this process never reaches the developer's server.
func TestInProcessTmuxReachesNoServer(t *testing.T) {
	testkit.SkipWithoutTmux(t)
	if _, err := tmux.ListPanes(); !errors.Is(err, tmux.ErrNoServer) {
		t.Errorf("tmux list-panes: %v, want no server", err)
	}
}

func TestEventsOutliveTheTask(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if out, err := s.Wisp(s.Home, "remove", "feat"); err != nil {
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
	s := newSandbox(t, testkit.AgentShell)
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "other", "--no-attach"); err != nil {
		t.Fatalf("wisp add other: %v\n%s", err, out)
	}
	pane := s.Pane("other", "agent")
	wsPane := s.Tmux("show-options", "-p", "-v", "-t", pane, "@ws_pane")
	if wsPane == "" {
		t.Fatal("other's agent pane isn't tagged")
	}

	// As other's agent would run it from its pane.
	if out, err := s.AsAgentIn(pane, s.Path("src/frontend"), nil, "add", "feat", "--no-attach"); err != nil {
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
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	var got []eventlog.Event
	s.WaitFor("setup to finish", func() bool {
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
	s.Repo("backend")
	for _, args := range [][]string{
		{"add", "feat", "--no-attach"},
		{"archive", "feat"},
		{"rename", "feat", "feat2"},
		{"resume", "feat2", "--no-attach"},
	} {
		if out, err := s.Wisp(s.Path("src/backend"), args...); err != nil {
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
	s.Repo("backend")
	for _, name := range []string{"feat", "other"} {
		if out, err := s.Wisp(s.Path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add %s: %v\n%s", name, err, out)
		}
	}
	// Stopped, so the rename gets as far as its collision check.
	if out, err := s.Wisp(s.Path("src/backend"), "archive", "feat"); err != nil {
		t.Fatalf("wisp archive feat: %v\n%s", err, out)
	}
	out, err := s.Wisp(s.Path("src/backend"), "rename", "feat", "other")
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

// fakeTask, fakePane and fakeAgent make the ids that fixtures give rows and
// tmux tags; each n is its own id.
func fakeTask(n uint64) string { return string(qidtest.ID[qid.Task](n)) }

func fakePane(n uint64) string { return string(qidtest.ID[qid.Pane](n)) }

func fakeAgent(n uint64) string { return string(qidtest.ID[qid.Agent](n)) }

// displayOf is a fake id's display id, for a row a test writes itself.
func displayOf(id string) string { return qid.Qid(id).DisplayID() }

// events reads the sandbox's event log.
func (s *sandbox) events(kind, taskName, repo string) []eventlog.Event {
	s.T.Helper()
	st, err := sqlite.Open(s.Path("state/wisp/wisp.db"))
	if err != nil {
		s.T.Fatal(err)
	}
	defer st.Close()
	got, err := eventlog.Find(st.DB, kind, taskName, repo, "")
	if err != nil {
		s.T.Fatal(err)
	}
	return got
}
