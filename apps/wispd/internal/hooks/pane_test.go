package hooks

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-status/notify"
	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// paneEnv is the envelope of a wisp pane command in tmux pane target, run
// at when, as the command sends it: the pane's tags as it read them.
func (f *fixture) paneEnv(target, event string, when time.Time, h wire.PaneHook) wire.HookEnvelope {
	f.t.Helper()
	data, err := json.Marshal(h)
	if err != nil {
		f.t.Fatal(err)
	}
	e, err := wire.NewEnvelope(wire.HarnessWisp, event, data, when)
	if err != nil {
		f.t.Fatal(err)
	}
	e.Pane, e.TmuxSocket = target, tmuxSocket
	f.mu.Lock()
	e.WsPane = f.panes[target].WsPane
	f.mu.Unlock()
	return e
}

// paneCmd posts a wisp pane command in target at when.
func (f *fixture) paneCmd(target, event string, when time.Time, h wire.PaneHook) wire.HookAnswer {
	f.t.Helper()
	return f.post(f.paneEnv(target, event, when, h), Request{})
}

// look sets whether you are looking at a tmux pane.
func (f *fixture) look(target string, looking bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.panes[target]
	p.Active, p.Looking = looking, looking
	f.panes[target] = p
}

// wisp pane status sets the pane's status as of the command's time,
// starting an agent of the harness it names in a pane with none; its
// status.changed asks for a note, and the window's icon is redrawn.
func TestPaneStatusSetsThePanesStatus(t *testing.T) {
	f := newFixture(t)
	if ans := f.paneCmd("%1", wire.EventPaneStatus, at(0), wire.PaneHook{Status: "needs_you", Agent: "omp"}); ans.Error != nil {
		t.Fatalf("pane status = %+v", ans.Error)
	}
	if got := f.status("%1"); got != status.NeedsYou {
		t.Fatalf("status = %q, want needs_you", got)
	}
	if got := f.value(`SELECT harness FROM agent WHERE id = ?`, string(f.open("%1"))); got != "omp" {
		t.Errorf("the pane's agent's harness = %q, want omp", got)
	}
	if got := f.value(`SELECT since FROM status`); got != sqlite.Stamp(at(0)) {
		t.Errorf("since = %q, want the command's time", got)
	}
	if c := f.lastChange(); !c.Notify || f.icons["@1"] == "" {
		t.Errorf("status.changed %+v, icon %q; want a note asked for and the icon drawn", c, f.icons["@1"])
	}

	f.paneCmd("%1", wire.EventPaneStatus, at(1), wire.PaneHook{})
	if got := f.status("%1"); got != status.None {
		t.Errorf("after none, status = %q", got)
	}
}

// A spooled wisp pane status older than the pane's status changes
// nothing: the newer one stands.
func TestALatePaneStatusChangesNothingNewer(t *testing.T) {
	f := newFixture(t)
	late := f.paneEnv("%1", wire.EventPaneStatus, at(3), wire.PaneHook{Status: "needs_you", Agent: "claude"})
	f.paneCmd("%1", wire.EventPaneStatus, at(5), wire.PaneHook{Status: "working", Agent: "claude"})
	f.replay(late)
	if got := f.status("%1"); got != status.Working {
		t.Errorf("status = %q, want working: the spooled command ran before it", got)
	}
}

// wisp pane register tags a pane in a wisp session and records where it is.
func TestPaneRegisterTagsAndRecordsThePane(t *testing.T) {
	f := newFixture(t)
	f.paneCmd("%2", wire.EventPaneRegister, at(0), wire.PaneHook{})
	if len(f.tagged) != 1 || f.tagged[0] != "%2" {
		t.Fatalf("wispd tagged %v, want %%2", f.tagged)
	}
	if got := f.value(`SELECT tmux_pane || ' ' || window FROM pane WHERE id = ?`, string(f.paneID("%2"))); got != "%2 @1" {
		t.Errorf("the pane's row has %q, want %%2 @1", got)
	}
}

// wisp pane seen marks a done pane idle and drops its note, only while
// you are looking at it.
func TestPaneSeenMarksADonePaneIdleOnlyWhenYouLook(t *testing.T) {
	f := newFixture(t)
	f.paneCmd("%1", wire.EventPaneStatus, at(0), wire.PaneHook{Status: "done", Agent: "claude"})
	f.paneCmd("%1", wire.EventPaneSeen, at(1), wire.PaneHook{})
	if got := f.status("%1"); got != status.Done {
		t.Fatalf("after passing through, status = %q, want done", got)
	}
	f.look("%1", true)
	f.paneCmd("%1", wire.EventPaneSeen, at(2), wire.PaneHook{})
	if got := f.status("%1"); got != status.Idle {
		t.Errorf("after looking, status = %q, want idle", got)
	}
	if got := f.value(`SELECT count(*) FROM pending_notification`); got != "0" {
		t.Errorf("pending notifications = %s, want the note dropped", got)
	}
}

// A spooled wisp pane seen older than a note's delay says nothing about
// where you look now: it is dropped. A newer one applies.
func TestASpooledPaneSeenOlderThanTheDelayIsDropped(t *testing.T) {
	f := newFixture(t)
	f.paneCmd("%1", wire.EventPaneStatus, at(0), wire.PaneHook{Status: "done", Agent: "claude"})
	f.look("%1", true)
	f.replay(f.paneEnv("%1", wire.EventPaneSeen, at(60).Add(-notify.Delay-time.Second), wire.PaneHook{}))
	if got := f.status("%1"); got != status.Done {
		t.Fatalf("after a seen from before the delay, status = %q, want done", got)
	}
	f.replay(f.paneEnv("%1", wire.EventPaneSeen, at(60).Add(-time.Second), wire.PaneHook{}))
	if got := f.status("%1"); got != status.Idle {
		t.Errorf("after a recent seen, status = %q, want idle", got)
	}
}

// wisp pane set-resume records the agent's resume command, with the owner
// the command found among its parents, which the envelope carries; the
// pane's agent is the harness the command names. --clear declines.
func TestPaneSetResumeRecordsTheOwnerFromTheEnvelope(t *testing.T) {
	f := newFixture(t)
	e := f.paneEnv("%1", wire.EventPaneSetResume, at(0), wire.PaneHook{Command: []string{"/bin/omp", "--resume", "s1"}})
	e.Cwd, e.Owner = "/w/feat", &wire.HookOwner{PID: 42, Started: "Sat Dec 13 12:00:00 2026"}
	if ans := f.post(e, Request{}); ans.Error != nil {
		t.Fatalf("set-resume = %+v", ans.Error)
	}
	id := f.open("%1")
	got := f.value(`SELECT harness || ' ' || resume_command || ' ' || resume_cwd || ' ' || owner_pid || ' ' || owner_started FROM agent WHERE id = ?`, string(id))
	if want := `omp ["/bin/omp","--resume","s1"] /w/feat 42 Sat Dec 13 12:00:00 2026`; got != want {
		t.Errorf("the agent's record = %q, want %q", got, want)
	}

	f.paneCmd("%1", wire.EventPaneSetResume, at(1), wire.PaneHook{Clear: true})
	if got := f.value(`SELECT COALESCE(resume_command, '') || '|' || restore_state FROM agent WHERE id = ?`, string(id)); got != "|"+agent.RestoreDeclined {
		t.Errorf("after --clear, the record = %q, want none, declined", got)
	}
}

// A wisp pane command whose apply fails is answered with the error, which
// the command reports; it counts as applied. A spooled one's is logged.
func TestAPaneCommandsErrorIsItsAnswer(t *testing.T) {
	f := newFixture(t)
	e := f.paneEnv("%1", wire.EventPaneStatus, at(0), wire.PaneHook{Status: "bogus"})
	ans, after, err := Apply(context.Background(), f.d, e, Request{})
	if err != nil {
		t.Fatalf("Apply = %v, want the error in the answer", err)
	}
	after()
	if ans.Error == nil || ans.Error.Code != string(errs.Usage) {
		t.Fatalf("answer = %+v, want a usage error", ans)
	}
	if got := f.status("%1"); got != status.None {
		t.Errorf("status = %q, want none", got)
	}
	if got := f.value(`SELECT count(*) FROM hook_inbox WHERE id = ?`, e.ID); got != "1" {
		t.Errorf("the failed envelope is in the inbox %s times, want once", got)
	}

	f.replay(f.paneEnv("%1", wire.EventPaneStatus, at(1), wire.PaneHook{Status: "bogus"}))
	if len(f.logs) < 2 {
		t.Errorf("wispd's log = %q, want both failures", f.logs)
	}
}
