package wire

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
)

func TestAcceptsAClientInsideTheDaemonsRange(t *testing.T) {
	for _, tc := range []struct {
		client int
		want   bool
	}{{0, false}, {1, true}, {2, true}, {3, false}} {
		if got := Accepts(1, 2, tc.client); got != tc.want {
			t.Errorf("Accepts(1, 2, %d) = %v, want %v", tc.client, got, tc.want)
		}
	}
}

func TestErrorReadsAsCodeAndMessage(t *testing.T) {
	var err error = &Error{Code: CodeNotOwner, Message: "uid 501 is not the owner"}
	if got, want := err.Error(), "not_owner: uid 501 is not the owner"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestHealthAndVersionKeepTheirJSONNames(t *testing.T) {
	h, err := json.Marshal(Health{OK: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(h), `{"ok":true}`; got != want {
		t.Errorf("Health = %s, want %s", got, want)
	}
	v, err := json.Marshal(Version{
		Build: "abc", API: 1, MinAPI: 1, PID: 42,
		Started: time.Date(2026, 12, 11, 1, 2, 3, 0, time.UTC), Exe: "/bin/wisp",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"build":"abc","api":1,"min_api":1,"pid":42,"started":"2026-12-11T01:02:03Z","exe":"/bin/wisp"}`
	if string(v) != want {
		t.Errorf("Version = %s, want %s", v, want)
	}
}

func TestWireCodesAreErrsCodes(t *testing.T) {
	if CodeNotFound != "not_found" || CodeInternal != "internal" {
		t.Errorf("CodeNotFound = %q, CodeInternal = %q; want not_found, internal", CodeNotFound, CodeInternal)
	}
	if CodeNotFound != string(errs.NotFound) || CodeInternal != string(errs.Internal) {
		t.Error("wire's codes differ from errs'")
	}
}

// A token in WISP_AGENT is one of the variables wisp keeps out of what it
// starts for you (tmux's windows, the picker, a resumed run): wire's name
// for it is actor's.
func TestTheTokenVariableIsAnAgentVariable(t *testing.T) {
	if EnvAgent != actor.EnvToken {
		t.Errorf("wire.EnvAgent = %s, actor.EnvToken = %s; want the same", EnvAgent, actor.EnvToken)
	}
	if !slices.Contains(actor.AgentVars(), EnvAgent) {
		t.Errorf("actor.AgentVars() = %v, want it to hold %s", actor.AgentVars(), EnvAgent)
	}
}

// A watch's updates are one JSON object a line: a line of the run's with
// its stream, the run's state, or its end. An end with no error is a run
// that completed.
func TestRunUpdatesKeepTheirJSONNames(t *testing.T) {
	for _, c := range []struct {
		u    RunUpdate
		want string
	}{
		{RunUpdate{Line: "wisp: removed feat-x/backend", Stream: StreamOut}, `{"line":"wisp: removed feat-x/backend","stream":"out"}`},
		{RunUpdate{Line: "wisp: cancelling", Stream: StreamErr}, `{"line":"wisp: cancelling","stream":"err"}`},
		{RunUpdate{State: &Run{ID: "r", State: "running", Activities: []Activity{}}}, `{"state":{"id":"r","display_id":"","workflow":"","version":0,"task_id":"","task":"","state":"running","caller":{"kind":""},"started_at":"0001-01-01T00:00:00Z","updated_at":"0001-01-01T00:00:00Z","activities":[]}}`},
		{RunUpdate{End: &End{}}, `{"end":{}}`},
		{RunUpdate{End: &End{Error: &Error{Code: "parked", Message: "feat-x: parked"}}}, `{"end":{"error":{"code":"parked","message":"feat-x: parked"}}}`},
	} {
		b, err := json.Marshal(c.u)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Errorf("%+v = %s, want %s", c.u, b, c.want)
		}
	}
}

// A command endpoint takes the client's environment and -v beside its
// own input, and answers with the run it started, to watch. The run
// actions are POSTs under the run's path.
func TestRunCommandsKeepTheirJSONNames(t *testing.T) {
	for _, c := range []struct {
		v    any
		want string
	}{
		{RunCommand{Env: []string{"A=1"}}, `{"env":["A=1"]}`},
		{RunCommand{Env: []string{}, Verbose: true}, `{"env":[],"verbose":true}`},
		{Started{ID: "qid::run:r", DisplayID: "r"}, `{"id":"qid::run:r","display_id":"r"}`},
		{RunUpdate{Line: "50%", Stream: StreamErr, Redraw: true}, `{"line":"50%","stream":"err","redraw":true}`},
		{Started{NoRun: true, Lines: []Line{{Text: "wisp: backend is already in feat-x", Stream: StreamOut}}},
			`{"id":"","display_id":"","lines":[{"text":"wisp: backend is already in feat-x","stream":"out"}],"no_run":true}`},
		{Started{ID: "qid::run:r", DisplayID: "r", Attach: "feat-x"}, `{"id":"qid::run:r","display_id":"r","attach":"feat-x"}`},
		{AddTask{RunCommand: RunCommand{Env: []string{}}, Name: "feat-x", Base: "main", About: "a", Brief: "# b\n", BriefGiven: true, Repos: []string{"backend"}, NoAttach: true},
			`{"env":[],"name":"feat-x","base":"main","about":"a","brief":"# b\n","brief_given":true,"repos":["backend"],"no_attach":true}`},
		{RemoveTask{RunCommand: RunCommand{Env: []string{}}, TaskRef: TaskRef{Ref: "feat-x/backend"}, Force: true, AllowUnpushed: true, DeleteBranch: true},
			`{"env":[],"ref":"feat-x/backend","force":true,"allow_unpushed":true,"delete_branch":true}`},
		{RemoveTask{RunCommand: RunCommand{Env: []string{}}, TaskRef: TaskRef{Ref: "feat-x"}}, `{"env":[],"ref":"feat-x"}`},
		{Started{ID: "qid::run:r", DisplayID: "r", InOwnSession: true}, `{"id":"qid::run:r","display_id":"r","in_own_session":true}`},
		{ArchiveTask{RunCommand: RunCommand{Env: []string{}}, TaskRef: TaskRef{Ref: "feat-x"}}, `{"env":[],"ref":"feat-x"}`},
		{ArchiveTask{RunCommand: RunCommand{Env: []string{}}}, `{"env":[],"ref":""}`},
		{RenameTask{RunCommand: RunCommand{Env: []string{}}, TaskRef: TaskRef{Ref: "feat-x"}, To: "feat-y", Branch: true},
			`{"env":[],"ref":"feat-x","to":"feat-y","branch":true}`},
		{RenameTask{RunCommand: RunCommand{Env: []string{}}, TaskRef: TaskRef{Ref: "feat-x"}, To: "feat-y"}, `{"env":[],"ref":"feat-x","to":"feat-y"}`},
		{Started{ID: "qid::run:r", DisplayID: "r", Queued: true, After: []Line{{Text: "wisp: restart it", Stream: StreamOut}}},
			`{"id":"qid::run:r","display_id":"r","after":[{"text":"wisp: restart it","stream":"out"}],"queued":true}`},
		{MigrateTask{RunCommand: RunCommand{Env: []string{}}, Task: "qid::task:t", Names: []string{"acme/feat=feat-x"}},
			`{"env":[],"task":"qid::task:t","names":["acme/feat=feat-x"]}`},
		{MigrateStep{TaskID: "qid::task:t", Task: "feat-x", OldName: "backend/feat-x", From: "/o", To: "/n/backend", Folder: "/n",
			Skip: "s", Live: true, Finish: true, Renamed: true, Own: true, Undoing: "r1", Going: "r2"},
			`{"task_id":"qid::task:t","task":"feat-x","old_name":"backend/feat-x","from":"/o","to":"/n/backend","folder":"/n",` +
				`"skip":"s","live":true,"finish":true,"renamed":true,"own":true,"undoing":"r1","going":"r2"}`},
		{Started{ID: "qid::run:r", DisplayID: "r", Following: true}, `{"id":"qid::run:r","display_id":"r","following":true}`},
		{MigrateDone{Undos: []MigrateUndo{{Run: Started{ID: "qid::run:r", DisplayID: "r", Following: true}, TaskID: "qid::task:t", Task: "feat-x"}}},
			`{"undos":[{"run":{"id":"qid::run:r","display_id":"r","following":true},"task_id":"qid::task:t","task":"feat-x"}],"moved":0}`},
		{MigratePlan{Steps: []MigrateStep{}, TasksDir: "/n", OldRoot: "/o", TrashDir: "/n/.trash", Trash: []string{"/o/.trash/a"},
			Unmanaged: []string{"/o/x"}, Lines: []Line{{Text: "wisp: warning: w", Stream: StreamErr}}},
			`{"steps":[],"tasks_dir":"/n","old_root":"/o","trash_dir":"/n/.trash","trash":["/o/.trash/a"],"unmanaged":["/o/x"],` +
				`"lines":[{"text":"wisp: warning: w","stream":"err"}]}`},
		{MigrateDone{Lines: []Line{{Text: "l", Stream: StreamErr}}, Stuck: []string{"qid::task:t"}, Moved: 2},
			`{"lines":[{"text":"l","stream":"err"}],"stuck":["qid::task:t"],"moved":2}`},
		{SetupTask{TaskRef: TaskRef{Ref: "feat-x/backend"}, Here: true}, `{"ref":"feat-x/backend","here":true}`},
		{SetupTask{}, `{"ref":""}`},
		{SetupSteps{Steps: []SetupStep{{Lines: []Line{{Text: "wisp: setup started in feat-x:setup", Stream: StreamOut}}},
			{Failed: true}, {Here: &SetupHere{Address: "feat-x/backend", Lock: "/s/setup-abcdefgh.lock"}}}},
			`{"steps":[{"lines":[{"text":"wisp: setup started in feat-x:setup","stream":"out"}]},{"failed":true},` +
				`{"here":{"address":"feat-x/backend","lock":"/s/setup-abcdefgh.lock"}}]}`},
		{SetupStarted{TaskRef: TaskRef{Ref: "feat-x/backend"}, Pane: "%3"}, `{"ref":"feat-x/backend","pane":"%3"}`},
		{SetupScript{Script: []string{"make"}, Env: map[string]string{"WISP_NAME": "feat-x"}, Exec: "env A=1", Log: "/l/1.log"},
			`{"script":["make"],"env":{"WISP_NAME":"feat-x"},"exec":"env A=1","log":"/l/1.log"}`},
		{SetupFinished{Exit: 3}, `{"exit":3}`},
		{SetupFinished{}, `{"exit":0}`},
		{SetupRun{ID: "qid::setup_run:r", DisplayID: "r", SetupScript: SetupScript{Script: []string{}, Log: "/l"}},
			`{"id":"qid::setup_run:r","display_id":"r","script":[],"log":"/l"}`},
		{SetupFinishedEvent{Run: "qid::setup_run:r", SetupFinished: SetupFinished{Exit: 1}}, `{"run":"qid::setup_run:r","exit":1}`},
		{SetupState{State: "failed", Address: "feat/backend", Log: "/l/1.log"}, `{"state":"failed","address":"feat/backend","log":"/l/1.log"}`},
		{SetupState{State: "not run"}, `{"state":"not run"}`},
		{PrunePlan{Candidates: []PruneCandidate{}}, `{"candidates":[]}`},
		{PruneCandidate{Worktree: "feat/backend", Task: "feat", Path: "/w", State: "worktree gone"},
			`{"worktree":"feat/backend","task":"feat","path":"/w","state":"worktree gone"}`},
		{PruneCandidate{Worktree: "feat/backend", Task: "feat", Path: "/w", State: "archived", Archived: true, Idle: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},
			`{"worktree":"feat/backend","task":"feat","path":"/w","state":"archived","archived":true,"idle":"2026-12-01T00:00:00Z"}`},
	} {
		b, err := json.Marshal(c.v)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Errorf("%+v = %s, want %s", c.v, b, c.want)
		}
	}
	if PathAddTask != "/v1/tasks/add" {
		t.Errorf("PathAddTask = %q", PathAddTask)
	}
	if PathRemoveTask != "/v1/tasks/remove" {
		t.Errorf("PathRemoveTask = %q", PathRemoveTask)
	}
	if PathArchiveTask != "/v1/tasks/archive" {
		t.Errorf("PathArchiveTask = %q", PathArchiveTask)
	}
	if PathRenameTask != "/v1/tasks/rename" {
		t.Errorf("PathRenameTask = %q", PathRenameTask)
	}
	for got, want := range map[string]string{PathMigrate: "/v1/migrate", PathMigrateUndo: "/v1/migrate/undo",
		PathMigrateRun: "/v1/migrate/run", PathMigrateTrash: "/v1/migrate/trash",
		PathResumeTask: "/v1/tasks/resume", PathRestore: "/v1/restore", PathPrune: "/v1/prune",
		PathImport: "/v1/import", PathExplain: "/v1/explain/"} {
		if got != want {
			t.Errorf("migrate path %q, want %q", got, want)
		}
	}
	if PathSetupTask != "/v1/tasks/setup" || PathSetup != "/v1/setup/" || PathSetupState != "/v1/setup" || EventSetupFinished != "setup-finished" {
		t.Errorf("setup's paths %q, %q and %q, its spooled event %q", PathSetupTask, PathSetup, PathSetupState, EventSetupFinished)
	}
	for action, want := range map[string]string{SetupStartedAction: "started", SetupFinishedAction: "finished",
		SetupRetryAction: "retry", SetupClosedAction: "closed"} {
		if action != want {
			t.Errorf("setup action %q, want %q", action, want)
		}
	}
	if got := SetupAction("qid::setup_run:r", SetupFinishedAction); got != "/v1/setup/qid::setup_run:r/finished" {
		t.Errorf("SetupAction = %q", got)
	}
	if got := SetupAction("a/b", SetupRetryAction); got != "/v1/setup/a%2Fb/retry" {
		t.Errorf("SetupAction of an id with a slash = %q, want it escaped", got)
	}
	if got := RunAction("qid::run:r", RunCancel); got != "/v1/runs/qid::run:r/cancel" {
		t.Errorf("RunAction = %q", got)
	}
	if got := RunAction("a/b", RunResume); got != "/v1/runs/a%2Fb/resume" {
		t.Errorf("RunAction of an id with a slash = %q, want it escaped", got)
	}
}

// An agent's glyph and words travel with it: the glyph is left out when
// it has none (idle, no status), the words never are.
func TestTaskAgentRoundTrips(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		a    TaskAgent
		want string
	}{
		{TaskAgent{Pane: "p1", TmuxPane: "%3", Window: "shell", Harness: "claude", Status: StatusNeedsYou, Reason: ReasonApproval,
			Glyph: "!", Said: "needs you (approval)", Since: at},
			`{"pane":"p1","tmux_pane":"%3","window":"shell","harness":"claude","status":"needs_you","reason":"approval",` +
				`"glyph":"!","said":"needs you (approval)","since":"2026-12-01T00:00:00Z"}`},
		{TaskAgent{Pane: "p2", Status: StatusIdle, Said: "idle", Since: at},
			`{"pane":"p2","tmux_pane":"","window":"","harness":"","status":"idle","said":"idle","since":"2026-12-01T00:00:00Z"}`},
	} {
		b, err := json.Marshal(c.a)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Errorf("%+v = %s, want %s", c.a, b, c.want)
		}
		var back TaskAgent
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatal(err)
		}
		if back != c.a {
			t.Errorf("round trip = %+v, want %+v", back, c.a)
		}
	}
}

// wisp explain's and wisp import's bodies keep their JSON names.
func TestExplainAndImportKeepTheirJSONNames(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		v    any
		want string
	}{
		{Import{DryRun: true}, `{"dry_run":true}`},
		{Import{}, `{}`},
		{Explain{Panes: []ExplainPane{{ID: "p1", TmuxPane: "%3", Window: "@1", Agent: "claude", Status: "needs you", Since: at,
			Events: []ExplainEvent{{At: at, Source: "hook", From: "no status", To: "needs you"}}}}},
			`{"panes":[{"id":"p1","tmux_pane":"%3","window":"@1","agent":"claude","status":"needs you","since":"2026-12-01T00:00:00Z",` +
				`"events":[{"at":"2026-12-01T00:00:00Z","source":"hook","from":"no status","to":"needs you"}]}]}`},
		{Explain{Panes: []ExplainPane{{ID: "p1", Events: []ExplainEvent{}}}, Lines: []Line{{Text: "w", Stream: StreamErr}}},
			`{"lines":[{"text":"w","stream":"err"}],"panes":[{"id":"p1","tmux_pane":"","window":"","agent":"","status":"","events":[]}]}`},
	} {
		b, err := json.Marshal(c.v)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Errorf("%+v = %s, want %s", c.v, b, c.want)
		}
	}
}
