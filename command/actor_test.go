package command

import (
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// fakeTask, fakePane and fakeAgent make the ids that fixtures give rows and
// tmux tags; each n is its own id.
func fakeTask(n uint64) string  { return string(qidtest.ID[qid.Task](n)) }
func fakePane(n uint64) string  { return string(qidtest.ID[qid.Pane](n)) }
func fakeAgent(n uint64) string { return string(qidtest.ID[qid.Agent](n)) }

// displayOf is a fake id's display id, for a row a test writes itself.
func displayOf(id string) string { return qid.Qid(id).DisplayID() }

// actingPID is the pane PID this test process runs under in fakeProcesses.
const actingPID = 100

// fakeProcesses stands in for ps and tmux: this process's parent is
// actingPID, a shell, and tmux lists panes, or fails with err, on
// fakeSocket's server unless a pane names another. It forgets the caller
// decided before and after.
func fakeProcesses(t *testing.T, panes []tmux.Pane, err error) {
	t.Helper()
	panes = slices.Clone(panes)
	for i := range panes {
		if panes[i].Socket == "" {
			panes[i].Socket = fakeSocket
		}
	}
	fakeProcessTable(t, []snapshot.Proc{{PID: os.Getpid(), PPID: actingPID, Args: "wisp"}, {PID: actingPID, PPID: 1, Args: "-zsh"}}, nil)
	oldPanes := listPanes
	listPanes = func() ([]tmux.Pane, error) { return panes, err }
	t.Cleanup(func() { listPanes = oldPanes })
}

// fakeProcessTable stands in for ps, which lists procs or fails with err.
// It forgets the caller decided before and after.
func fakeProcessTable(t *testing.T, procs []snapshot.Proc, err error) {
	t.Helper()
	old := readProcesses
	readProcesses = func() ([]snapshot.Proc, error) { return procs, err }
	forgetActor()
	t.Cleanup(func() { readProcesses = old; forgetActor() })
}

// fakeSocket is the tmux server fake panes are listed on, and fakeTMUX
// the $TMUX of a process inside it.
const (
	fakeSocket = "/tmp/wisp-test/tmux"
	fakeTMUX   = fakeSocket + ",100,0"
)

// inTmuxPane makes this process one typed into tmux pane, on fakeSocket's
// server: $TMUX and $TMUX_PANE, as tmux sets them.
func inTmuxPane(t *testing.T, pane string) {
	t.Helper()
	t.Setenv("TMUX", fakeTMUX)
	t.Setenv("TMUX_PANE", pane)
}

// Claude among this process's parents, below its pane's shell, makes it
// an agent with no AI_AGENT; Claude above the pane (it started the tmux
// server, or runs the tests) doesn't.
func TestAClaudeParentInThePaneIsAnAgent(t *testing.T) {
	panes := []tmux.Pane{{ID: "%5", PID: actingPID, WsPane: fakePane(1), WsSession: fakeTask(1)}}
	for _, c := range []struct {
		name  string
		procs []snapshot.Proc
		want  string
	}{
		{"claude in the pane", []snapshot.Proc{{PID: os.Getpid(), PPID: 150, Args: "wisp"}, {PID: 150, PPID: actingPID, Args: "claude"}, {PID: actingPID, PPID: 1, Args: "-zsh"}}, actor.Agent},
		{"claude above the pane", []snapshot.Proc{{PID: os.Getpid(), PPID: actingPID, Args: "wisp"}, {PID: actingPID, PPID: 50, Args: "-zsh"}, {PID: 50, PPID: 1, Args: "claude"}}, actor.User},
	} {
		t.Run(c.name, func(t *testing.T) {
			fakeProcesses(t, panes, nil)
			fakeProcessTable(t, c.procs, nil)
			inTmuxPane(t, "%5") // where you typed it
			if got := caller().Kind; got != c.want {
				t.Errorf("caller().Kind = %s, want %s", got, c.want)
			}
		})
	}
}

// The caller is decided once per process: one ps and one tmux
// list-panes per command, however often it asks.
func TestTheCallerIsDecidedOnce(t *testing.T) {
	fakeProcesses(t, []tmux.Pane{{ID: "%5", PID: actingPID, WsPane: fakePane(1), WsSession: fakeTask(1)}}, nil)
	lists, reads := 0, 0
	listed, read := listPanes, readProcesses
	listPanes = func() ([]tmux.Pane, error) { lists++; return listed() }
	readProcesses = func() ([]snapshot.Proc, error) { reads++; return read() }
	t.Setenv("AI_AGENT", "claude-code")
	if first, second := caller(), caller(); first.Kind != actor.Agent || !reflect.DeepEqual(second, first) {
		t.Errorf("caller() = %+v, then %+v; want an agent twice", first, second)
	}
	if !isAgent() {
		t.Error("isAgent() = false after caller found an agent")
	}
	if lists > 1 || reads > 1 {
		t.Errorf("tmux listed panes %d times and ps ran %d times, want at most once each", lists, reads)
	}
}

// When ps fails an agent is still an agent, and hook.log says why.
func TestAnAgentWhosePsFailsIsStillAnAgent(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	fakeProcesses(t, []tmux.Pane{{ID: "%5", PID: actingPID, WsPane: fakePane(1), WsSession: fakeTask(1)}}, nil)
	fakeProcessTable(t, nil, errors.New("ps: exit status 1"))
	t.Setenv("AI_AGENT", "claude-code")
	if got := caller().Kind; got != actor.Agent {
		t.Errorf("caller().Kind = %s, want agent", got)
	}
	b, err := os.ReadFile(hookLog())
	if err != nil || !strings.Contains(string(b), "reading this process's parents: ps: exit status 1") {
		t.Errorf("hook.log = %q (%v), want it to say ps failed", b, err)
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

// A token (even one that matches nothing) or AI_AGENT makes an agent;
// CLAUDECODE alone doesn't.
func TestIsAgent(t *testing.T) {
	fakeProcesses(t, nil, tmux.ErrNoServer)
	for _, c := range []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"AI_AGENT", map[string]string{"AI_AGENT": "claude-code"}, true},
		{"a token", map[string]string{wire.EnvAgent: "wa1.junk"}, true},
		{"CLAUDECODE alone", map[string]string{"CLAUDECODE": "1"}, false},
		{"none", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			if got := isAgent(); got != c.want {
				t.Errorf("isAgent() = %v, want %v", got, c.want)
			}
		})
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
