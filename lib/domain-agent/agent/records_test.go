package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/pane"
	"wisp/lib/gateway/sqlite"
)

var (
	taskID1 = qidtest.ID[qid.Task](1).Qid()
	taskID2 = qidtest.ID[qid.Task](2).Qid()
)

// paneNumbers gives each pane its own qid; the tests name panes by a short
// label.
var paneNumbers = map[string]uint64{
	"p1": 1, "p2": 2, "p3": 3, "p": 4, "q": 5,
	"a": 6, "b": 7, "gone": 8, "setup": 9, "ended": 10, "oldsetup": 11,
}

func paneOf(t testing.TB, label string) pane.ID {
	t.Helper()
	n, ok := paneNumbers[label]
	if !ok {
		t.Fatalf("no pane labelled %q", label)
	}
	return qidtest.ID[qid.Pane](n)
}

// fatalTB records a Fatalf and stops the goroutine, as testing.T does.
type fatalTB struct {
	testing.TB
	failed string
}

func (f *fatalTB) Fatalf(format string, args ...any) {
	f.failed = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func TestPaneHelperFailsOnAnUnknownLabel(t *testing.T) {
	f := &fatalTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		paneOf(f, "nope")
	}()
	<-done
	if f.failed == "" {
		t.Errorf("pane(\"nope\") didn't fail the test")
	}
}

// fixture holds a store with one task. The tests write the pane rows, and
// the conversation rows Get and List read, themselves: agent can't import
// the domains that normally do.
type fixture struct {
	st     *sqlite.Store
	taskID qid.Qid
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.Exec(`INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, 'feat', ?, ?)`,
		string(taskID1), taskID1.DisplayID(), t.TempDir(), sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'feat')`, string(taskID1), string(taskID1)); err != nil {
		t.Fatal(err)
	}
	return &fixture{st: st, taskID: taskID1}
}

func (f *fixture) register(t *testing.T, id pane.ID, tmuxPane, window string) {
	t.Helper()
	f.registerIn(t, id, f.taskID, tmuxPane, window)
}

// registerIn writes a pane in session sessionID.
func (f *fixture) registerIn(t *testing.T, id pane.ID, sessionID qid.Qid, tmuxPane, window string) {
	t.Helper()
	if _, err := f.st.DB.Exec(`INSERT INTO pane (id, display_id, session_id, tmux_pane, window, created_at)
		VALUES (?, ?, ?, NULLIF(?, ''), ?, ?)`, string(id), id.DisplayID(), string(sessionID), tmuxPane, window, sqlite.Now()); err != nil {
		t.Fatal(err)
	}
}

// start starts an agent in a pane and returns its id.
func (f *fixture) start(t *testing.T, paneID pane.ID, source, sessionID string) ID {
	t.Helper()
	id, err := Start(f.st, paneID, f.taskID, "claude", source, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// converse records that an agent is in a conversation, as conversation.New
// does.
func (f *fixture) converse(t *testing.T, agentID ID, sessionID, title string) {
	t.Helper()
	if _, err := f.st.DB.Exec(`INSERT INTO conversation (agent_id, session_id, name, started_at) VALUES (?, ?, NULLIF(?, ''), ?)`,
		string(agentID), sessionID, title, sqlite.Now()); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) current(t *testing.T, paneID pane.ID) ID {
	t.Helper()
	id, ok, err := Current(f.st, paneID)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return ""
	}
	return id
}

// ended reads an agent's ended_at and pane.
func (f *fixture) ended(t *testing.T, agentID ID) (endedAt string, paneID pane.ID) {
	t.Helper()
	if err := f.st.DB.QueryRow(`SELECT COALESCE(ended_at, ''), COALESCE(pane_id, '') FROM agent WHERE id = ?`, string(agentID)).
		Scan(&endedAt, &paneID); err != nil {
		t.Fatal(err)
	}
	return endedAt, paneID
}

func TestStartKeepsTheAgentOnClearAndCompact(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	id := f.start(t, paneOf(t, "p1"), SourceStartup, "A")
	f.converse(t, id, "A", "")

	for _, source := range []string{SourceClear, SourceCompact, SourceRestore, SourceResume} {
		// A resume of its own conversation keeps it too.
		if got := f.start(t, paneOf(t, "p1"), source, "A"); got != id {
			t.Errorf("%s started agent %s, want the pane's agent %s kept", source, got, id)
		}
	}
	if got := f.current(t, paneOf(t, "p1")); got != id {
		t.Errorf("the pane's agent = %q, want %s", got, id)
	}
	if at, _ := f.ended(t, id); at != "" {
		t.Errorf("the kept agent ended at %s", at)
	}
}

func TestStartBeginsANewAgentOnAFreshStart(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	if got := f.current(t, paneOf(t, "p1")); got != "" {
		t.Fatalf("a new pane has agent %s", got)
	}
	old := f.start(t, paneOf(t, "p1"), SourceStartup, "A")
	before := time.Now().UTC()
	fresh := f.start(t, paneOf(t, "p1"), SourceStartup, "B")

	if fresh == old || fresh == "" {
		t.Fatalf("the fresh start's agent = %q, want a new one (old %s)", fresh, old)
	}
	if got := f.current(t, paneOf(t, "p1")); got != fresh {
		t.Errorf("the pane's agent = %q, want %s", got, fresh)
	}
	at, _ := f.ended(t, old)
	ended, err := time.Parse(time.RFC3339Nano, at)
	if err != nil || ended.Before(before.Add(-time.Second)) {
		t.Errorf("the old agent's ended_at = %q (%v), want now", at, err)
	}
	if at != sqlite.Stamp(ended) {
		t.Errorf("ended_at = %q, want it written as Stamp writes times", at)
	}
	var harness string
	if err := f.st.DB.QueryRow(`SELECT harness FROM agent WHERE id = ?`, fresh).Scan(&harness); err != nil || harness != "claude" {
		t.Errorf("the new agent's harness = %q (%v), want claude", harness, err)
	}

	// A pane with no open agent starts one, whatever the source.
	f.register(t, paneOf(t, "p2"), "%2", "@1")
	if id := f.start(t, paneOf(t, "p2"), SourceClear, ""); id == "" || f.current(t, paneOf(t, "p2")) != id {
		t.Errorf("a /clear in a pane with no agent: agent %q, current %q", id, f.current(t, paneOf(t, "p2")))
	}
}

func TestStartReopensAnEndedAgentOnResume(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	f.register(t, paneOf(t, "p2"), "%2", "@1")
	quit := f.start(t, paneOf(t, "p1"), SourceStartup, "S")
	f.converse(t, quit, "S", "")
	f.start(t, paneOf(t, "p1"), SourceStartup, "T") // you quit it: a fresh start in its pane ended it
	other := f.start(t, paneOf(t, "p2"), SourceStartup, "U")

	got := f.start(t, paneOf(t, "p2"), SourceResume, "S")
	if got != quit {
		t.Fatalf("resuming S started agent %s, want its agent %s reopened", got, quit)
	}
	if at, paneID := f.ended(t, quit); at != "" || paneID != paneOf(t, "p2") {
		t.Errorf("the reopened agent: ended_at %q, pane %q, want open in p2", at, paneID)
	}
	if at, _ := f.ended(t, other); at == "" {
		t.Errorf("p2's agent %s is still open", other)
	}
	if got := f.current(t, paneOf(t, "p2")); got != quit {
		t.Errorf("p2's agent = %q, want %s", got, quit)
	}
}

func TestStartBeginsANewAgentWhenTheResumedConversationIsOpenElsewhere(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	f.register(t, paneOf(t, "p2"), "%2", "@1")
	running := f.start(t, paneOf(t, "p1"), SourceStartup, "S")
	f.converse(t, running, "S", "")

	got := f.start(t, paneOf(t, "p2"), SourceResume, "S")
	if got == running || got == "" {
		t.Fatalf("resuming S in p2 gave agent %q, want a new one (S's agent %s still runs in p1)", got, running)
	}
	if at, paneID := f.ended(t, running); at != "" || paneID != paneOf(t, "p1") {
		t.Errorf("S's agent: ended_at %q, pane %q, want it left open in p1", at, paneID)
	}
}

// A task stopped before migration 10 has ended agents: restore still finds
// their resume records, one per pane, and keeps each pane's agent.
func TestRestoreFindsResumesOfStoppedTasks(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "", "@1")
	stamp := func(min int) string { return sqlite.Stamp(time.Date(2026, 12, 1, 9, min, 0, 0, time.UTC)) }
	older, last := qidtest.ID[qid.Agent](1), qidtest.ID[qid.Agent](2)
	for _, a := range []struct {
		id           ID
		cmd, started string
	}{
		{older, `["claude","--resume","old"]`, stamp(0)},
		{last, `["claude","--resume","S"]`, stamp(5)},
	} {
		if _, err := f.st.DB.Exec(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, resume_command, resume_cwd,
			started_at, ended_at) VALUES (?, ?, ?, ?, 'claude', ?, '/wt', ?, ?)`, string(a.id), a.id.DisplayID(), string(f.taskID), string(paneOf(t, "p1")), a.cmd, a.started, stamp(30)); err != nil {
			t.Fatal(err)
		}
	}

	rs, err := SessionResumes(f.st, f.taskID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].PaneID != paneOf(t, "p1") || len(rs[0].Command) != 3 || rs[0].Command[2] != "S" || rs[0].Cwd != "/wt" {
		t.Fatalf("SessionResumes = %+v, want p1's last agent's record only", rs)
	}
	if !HasResume(f.st, paneOf(t, "p1")) {
		t.Error("HasResume = false")
	}
	if err := MarkRestore(f.st, paneOf(t, "p1"), RestoreTried); err != nil {
		t.Fatal(err)
	}
	if r, err := GetResume(f.st, paneOf(t, "p1")); err != nil || r.RestoreState != RestoreTried || r.Command[2] != "S" {
		t.Errorf("GetResume = %+v, %v", r, err)
	}

	// Restore keeps the pane's agent: the last one is reopened.
	if got := f.start(t, paneOf(t, "p1"), SourceRestore, ""); got != last {
		t.Errorf("restore gave agent %s, want %s", got, last)
	}
	if got := f.current(t, paneOf(t, "p1")); got != last {
		t.Errorf("the pane's agent = %q, want %s", got, last)
	}
}

func TestGetReadsTheAgentsLatestConversation(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	if got, err := Get(f.st, paneOf(t, "p1")); err != nil || got != (Info{}) {
		t.Errorf("a pane with no agent: %+v, %v", got, err)
	}
	id := f.start(t, paneOf(t, "p1"), SourceStartup, "A")
	f.converse(t, id, "A", "Old")
	f.converse(t, id, "B", "New")
	if got, err := Get(f.st, paneOf(t, "p1")); err != nil || got.SessionID != "B" || got.Title != "New" {
		t.Errorf("Get = %+v, %v, want B's", got, err)
	}
}

func TestResumeRecordRoundTripAndClear(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	f.start(t, paneOf(t, "p1"), SourceStartup, "")
	rec := Resume{Command: []string{"claude", "--resume", "S"}, Cwd: "/wt", OwnerPID: 42, OwnerStarted: "Mon Dec  7 09:00:00 2026"}
	if err := SetResume(f.st, paneOf(t, "p1"), rec); err != nil {
		t.Fatal(err)
	}
	if err := MarkRestore(f.st, paneOf(t, "p1"), RestoreTried); err != nil {
		t.Fatal(err)
	}
	if err := SetResume(f.st, paneOf(t, "p1"), rec); err != nil { // re-recorded: the try succeeded
		t.Fatal(err)
	}
	got, err := GetResume(f.st, paneOf(t, "p1"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Command) != 3 || got.Cwd != "/wt" || got.OwnerPID != 42 || got.OwnerStarted != rec.OwnerStarted || got.RestoreState != "" ||
		got.SessionID != f.taskID || got.TmuxPane != "%1" {
		t.Errorf("resume = %+v", got)
	}
	if err := SetResumeCwd(f.st, paneOf(t, "p1"), "/wt/sub"); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetResume(f.st, paneOf(t, "p1")); got.Cwd != "/wt/sub" {
		t.Errorf("cwd = %q", got.Cwd)
	}
	if err := ClearResume(f.st, paneOf(t, "p1")); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetResume(f.st, paneOf(t, "p1")); got.Command != nil {
		t.Errorf("after clear = %+v", got)
	}
}

func TestSetResumeNeedsAnOpenAgent(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	if err := SetResume(f.st, paneOf(t, "p1"), Resume{Command: []string{"claude"}}); err == nil {
		t.Error("recorded a resume command for a pane with no agent")
	}
}

func TestDeclineResumeIsRemembered(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	f.start(t, paneOf(t, "p1"), SourceStartup, "")
	if err := SetResume(f.st, paneOf(t, "p1"), Resume{Command: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	if err := DeclineResume(f.st, paneOf(t, "p1")); err != nil {
		t.Fatal(err)
	}
	if HasResume(f.st, paneOf(t, "p1")) || !ResumeDeclined(f.st, paneOf(t, "p1")) {
		t.Errorf("after decline: has %v, declined %v", HasResume(f.st, paneOf(t, "p1")), ResumeDeclined(f.st, paneOf(t, "p1")))
	}
}

func TestRecordedListsTheLivePanesWithAnOwner(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	f.register(t, paneOf(t, "p2"), "%2", "@1")
	f.start(t, paneOf(t, "p1"), SourceStartup, "")
	f.start(t, paneOf(t, "p2"), SourceStartup, "")
	if err := SetResume(f.st, paneOf(t, "p1"), Resume{Command: []string{"claude"}, OwnerPID: 7}); err != nil {
		t.Fatal(err)
	}
	got, err := Recorded(f.st)
	if err != nil || len(got) != 1 || got[0].PaneID != paneOf(t, "p1") || got[0].TmuxPane != "%1" {
		t.Errorf("Recorded = %+v, %v", got, err)
	}
}

func TestMarkRestoreDropsTheDeadOwner(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	f.start(t, paneOf(t, "p1"), SourceStartup, "")
	if err := SetResume(f.st, paneOf(t, "p1"), Resume{Command: []string{"claude", "--resume", "S"}, OwnerPID: 42, OwnerStarted: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := MarkRestore(f.st, paneOf(t, "p1"), RestoreTried); err != nil {
		t.Fatal(err)
	}
	got, _ := GetResume(f.st, paneOf(t, "p1"))
	if got.OwnerPID != 0 || got.OwnerStarted != "" || got.RestoreState != RestoreTried || len(got.Command) != 3 {
		t.Errorf("after MarkRestore = %+v, want the command kept, tried and no owner", got)
	}
}

func TestMoveResumeDirsMovesEachAgentsFolder(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "agent")
	f.register(t, paneOf(t, "p2"), "%2", "terminal")
	f.start(t, paneOf(t, "p1"), SourceStartup, "")
	f.start(t, paneOf(t, "p2"), SourceStartup, "")
	if err := SetResume(f.st, paneOf(t, "p1"), Resume{Command: []string{"claude"}, Cwd: "/old"}); err != nil {
		t.Fatal(err)
	}
	if err := SetResume(f.st, paneOf(t, "p2"), Resume{Command: []string{"claude"}}); err != nil { // no folder
		t.Fatal(err)
	}
	tx, err := f.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var seen []pane.ID
	if err := MoveResumeDirs(tx, f.taskID, func(cwd string, paneID pane.ID) string {
		seen = append(seen, paneID)
		return "/new/" + string(paneID)
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != paneOf(t, "p1") {
		t.Errorf("moved the folders of %v, want p1's only", seen)
	}
	if r, _ := GetResume(f.st, paneOf(t, "p1")); r.Cwd != "/new/"+string(paneOf(t, "p1")) {
		t.Errorf("p1's resume folder = %q", r.Cwd)
	}
	if r, _ := GetResume(f.st, paneOf(t, "p2")); r.Cwd != "" {
		t.Errorf("p2's resume folder = %q, want none", r.Cwd)
	}
}

// An agent that quits ends; its resume record stays as it was, and the
// pane has no open agent until the next start.
func TestEndEndsTheOpenAgentAndKeepsItsResume(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	if err := End(f.st, paneOf(t, "p1"), time.Now()); err != nil { // no agent: nothing to end
		t.Fatal(err)
	}
	id := f.start(t, paneOf(t, "p1"), SourceStartup, "S")
	if err := SetResume(f.st, paneOf(t, "p1"), Resume{Command: []string{"claude", "--resume", "S"}, Cwd: "/wt"}); err != nil {
		t.Fatal(err)
	}
	if err := End(f.st, paneOf(t, "p1"), time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if got := f.current(t, paneOf(t, "p1")); got != id {
		t.Errorf("End for a status older than the agent ended it")
	}
	if err := End(f.st, paneOf(t, "p1"), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := f.current(t, paneOf(t, "p1")); got != "" {
		t.Errorf("after End, the pane's agent = %q, want none", got)
	}
	if at, paneID := f.ended(t, id); at == "" || paneID != paneOf(t, "p1") {
		t.Errorf("the ended agent: ended_at %q, pane %q", at, paneID)
	}
	if r, _ := GetResume(f.st, paneOf(t, "p1")); len(r.Command) != 3 || r.Cwd != "/wt" {
		t.Errorf("after End, the resume record = %+v, want it kept", r)
	}
}

// A hook naming a harness keeps the pane's open agent, and starts one in a
// pane with none.
func TestStartFromAHookKeepsTheOpenAgent(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	id := f.start(t, paneOf(t, "p1"), SourceHook, "")
	if id == "" || f.current(t, paneOf(t, "p1")) != id {
		t.Fatalf("a hook in a pane with no agent: agent %q, current %q", id, f.current(t, paneOf(t, "p1")))
	}
	if got := f.start(t, paneOf(t, "p1"), SourceHook, ""); got != id {
		t.Errorf("a second hook gave agent %s, want %s kept", got, id)
	}
}

// An agent reopened in a pane keeps its old started_at: the pane's last
// agent is the one that left it last, not the one that started last.
func TestTheLatestAgentIsTheOneThatLeftThePaneLast(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p"), "%1", "@1")
	f.register(t, paneOf(t, "q"), "", "@1")
	a := f.start(t, paneOf(t, "p"), SourceStartup, "S") // 09:00 in P
	f.converse(t, a, "S", "")
	if err := SetResume(f.st, paneOf(t, "p"), Resume{Command: []string{"claude", "--resume", "S"}}); err != nil {
		t.Fatal(err)
	}
	if err := End(f.st, paneOf(t, "p"), time.Now()); err != nil {
		t.Fatal(err)
	}
	b := f.start(t, paneOf(t, "q"), SourceStartup, "T") // 10:00 in Q
	if err := SetResume(f.st, paneOf(t, "q"), Resume{Command: []string{"claude", "--resume", "T"}}); err != nil {
		t.Fatal(err)
	}
	if err := End(f.st, paneOf(t, "q"), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := f.start(t, paneOf(t, "q"), SourceResume, "S"); got != a { // A reopened in Q
		t.Fatalf("resuming S gave agent %s, want %s", got, a)
	}
	if err := End(f.st, paneOf(t, "q"), time.Now()); err != nil { // and ends after B
		t.Fatal(err)
	}

	rs, err := SessionResumes(f.st, f.taskID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].PaneID != paneOf(t, "q") || rs[0].Command[2] != "S" {
		t.Errorf("SessionResumes = %+v, want Q's record from A, the agent that left it last", rs)
	}
	if got := f.start(t, paneOf(t, "q"), SourceRestore, ""); got != a {
		t.Errorf("restore reopened %s in Q, want A (%s), not B (%s)", got, a, b)
	}
}

// The 5-second check finding a harness running keeps the pane's open
// agent. In a pane with none, it starts as a resume of the conversation the
// harness is in: a conversation whose agent ended reopens that agent.
func TestStartFromTheCheckKeepsTheOpenAgentOrResumes(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	f.register(t, paneOf(t, "p2"), "%2", "@1")
	quit := f.start(t, paneOf(t, "p1"), SourceStartup, "S")
	f.converse(t, quit, "S", "")
	other := f.start(t, paneOf(t, "p2"), SourceStartup, "T")
	f.converse(t, other, "T", "")
	for _, p := range []pane.ID{paneOf(t, "p1"), paneOf(t, "p2")} {
		if err := End(f.st, p, time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	if got := f.start(t, paneOf(t, "p1"), SourceCheck, "S"); got != quit {
		t.Fatalf("the check in a pane with no agent gave %s, want S's agent %s reopened", got, quit)
	}
	if got := f.start(t, paneOf(t, "p1"), SourceCheck, "T"); got != quit {
		t.Errorf("the check gave %s, want the pane's open agent %s kept", got, quit)
	}
	if at, _ := f.ended(t, other); at == "" {
		t.Errorf("T's agent was reopened though the pane had an open agent")
	}
	f.register(t, paneOf(t, "p3"), "%3", "@1")
	if got := f.start(t, paneOf(t, "p3"), SourceCheck, "unknown"); got == "" || got == quit || got == other {
		t.Errorf("the check in a pane with no agent, in a conversation wisp doesn't know, gave %q, want a new agent", got)
	}
}

// A pane belongs to its session, not to its agent's task.
func TestSessionResumesFollowsTheSessionColumn(t *testing.T) {
	f := newFixture(t)
	if _, err := f.st.DB.Exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'other')`, taskID2, taskID2); err != nil {
		t.Fatal(err)
	}
	f.registerIn(t, paneOf(t, "p1"), taskID2, "%1", "@1")
	f.start(t, paneOf(t, "p1"), SourceStartup, "")
	if err := SetResume(f.st, paneOf(t, "p1"), Resume{Command: []string{"claude", "--resume", "S"}}); err != nil {
		t.Fatal(err)
	}

	rs, err := SessionResumes(f.st, taskID2)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].PaneID != paneOf(t, "p1") || rs[0].SessionID != taskID2 {
		t.Errorf("SessionResumes(t2) = %+v, want p1's record in session t2", rs)
	}
	if rs, err := SessionResumes(f.st, f.taskID); err != nil || len(rs) != 0 {
		t.Errorf("SessionResumes(%s) = %+v, %v; want none", f.taskID, rs, err)
	}
}

func TestStartGivesAnAgentQid(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	id := f.start(t, paneOf(t, "p1"), SourceStartup, "A")

	q := id
	var display, startedAt string
	if err := f.st.DB.QueryRow(`SELECT display_id, started_at FROM agent WHERE id = ?`, string(id)).Scan(&display, &startedAt); err != nil {
		t.Fatal(err)
	}
	if display != q.DisplayID() {
		t.Errorf("display_id = %q, want the qid's, %q", display, q.DisplayID())
	}
	started, err := time.Parse(time.RFC3339Nano, startedAt)
	if err != nil {
		t.Fatal(err)
	}
	if want := started.Truncate(time.Millisecond); !q.Qid().Time().Equal(want) {
		t.Errorf("the qid's time = %v, want started_at's millisecond, %v", q.Qid().Time(), want)
	}
}

// An empty restore state is a value, not "no state": MarkRestore stores ”
// (not NULL), as it did before sqlc.
func TestMarkRestoreStoresAnEmptyStateAsText(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "", "@1")
	f.start(t, paneOf(t, "p1"), SourceStartup, "S")
	if err := MarkRestore(f.st, paneOf(t, "p1"), RestoreTried); err != nil {
		t.Fatal(err)
	}
	if err := MarkRestore(f.st, paneOf(t, "p1"), ""); err != nil {
		t.Fatal(err)
	}
	var state sql.NullString
	if err := f.st.DB.QueryRow(`SELECT restore_state FROM agent`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if !state.Valid || state.String != "" {
		t.Errorf("restore_state after MarkRestore(\"\") = %+v, want '' (not NULL)", state)
	}
}

// MoveResumeDirsIn is MoveResumeDirs for wisp migrate and wisp rename,
// checking task/<why> on the task first: with no caller, or as an agent
// the key refuses, it moves nothing.
func TestMoveResumeDirsInChecksItsWhy(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "agent")
	f.start(t, paneOf(t, "p1"), SourceStartup, "")
	if err := SetResume(f.st, paneOf(t, "p1"), Resume{Command: []string{"claude"}, Cwd: "/old"}); err != nil {
		t.Fatal(err)
	}
	move := func(string, pane.ID) string { return "/new" }
	agent := actor.With(context.Background(), actor.Actor{Kind: actor.Agent, TaskID: string(f.taskID),
		Scope: actor.Scope{Tasks: []string{string(f.taskID)}}})
	if err := MoveResumeDirsIn(context.Background(), f.st.DB, check.Rename, f.taskID, move); !errors.Is(err, check.ErrNoCaller) {
		t.Errorf("with no caller = %v, want ErrNoCaller", err)
	}
	const refused = "agents can't rename a task: it moves the task's folder, branches and session under its agents; ask the user"
	if err := MoveResumeDirsIn(agent, f.st.DB, check.Rename, f.taskID, move); err == nil || err.Error() != refused {
		t.Errorf("as an agent of the task = %v, want %q", err, refused)
	}
	if r, _ := GetResume(f.st, paneOf(t, "p1")); r.Cwd != "/old" {
		t.Fatalf("a refused move moved the folder to %s", r.Cwd)
	}
	user := actor.With(context.Background(), actor.Actor{Kind: actor.User})
	if err := MoveResumeDirsIn(user, f.st.DB, check.Rename, f.taskID, move); err != nil {
		t.Fatal(err)
	}
	if r, _ := GetResume(f.st, paneOf(t, "p1")); r.Cwd != "/new" {
		t.Errorf("p1's resume folder = %q, want /new", r.Cwd)
	}
}

func TestSetTokenHashReplacesTheOldSecret(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "1")
	id := f.start(t, paneOf(t, "p1"), SourceStartup, "")

	got, ok, err := ByID(f.st.DB, id)
	if err != nil || !ok {
		t.Fatalf("ByID = %+v, %v, %v", got, ok, err)
	}
	if got.HasToken || got.ID != id || got.TaskID != f.taskID || got.PaneID != paneOf(t, "p1") || got.Harness != "claude" || !got.Open {
		t.Fatalf("a new agent = %+v, want open in p1 with no token", got)
	}

	first, second := sha256.Sum256([]byte("one")), sha256.Sum256([]byte("two"))
	if err := SetTokenHash(f.st.DB, id, first); err != nil {
		t.Fatal(err)
	}
	if got, _, _ = ByID(f.st.DB, id); !got.HasToken || got.TokenHash != first {
		t.Fatalf("after the first hash: %+v", got)
	}
	var stored string
	if err := f.st.DB.QueryRow(`SELECT token_hash FROM agent WHERE id = ?`, string(id)).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != hex.EncodeToString(first[:]) || stored != strings.ToLower(stored) {
		t.Errorf("stored token_hash = %q, want %s in lowercase hex", stored, hex.EncodeToString(first[:]))
	}

	if err := SetTokenHash(f.st.DB, id, second); err != nil {
		t.Fatal(err)
	}
	if got, _, _ = ByID(f.st.DB, id); got.TokenHash != second {
		t.Errorf("after the second hash: %+v; the old secret still matches", got)
	}
}

func TestSetTokenHashRefusesAnUnknownAgent(t *testing.T) {
	f := newFixture(t)
	if err := SetTokenHash(f.st.DB, qidtest.ID[qid.Agent](99), sha256.Sum256(nil)); err == nil {
		t.Error("SetTokenHash on an agent that doesn't exist succeeded")
	}
}

func TestByIDFindsNothingForAnUnknownAgent(t *testing.T) {
	f := newFixture(t)
	if _, ok, err := ByID(f.st.DB, qidtest.ID[qid.Agent](99)); ok || err != nil {
		t.Errorf("ByID of an unknown agent = %v, %v; want false, nil", ok, err)
	}
}

func TestByIDSaysWhetherTheAgentHasEnded(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "1")
	id := f.start(t, paneOf(t, "p1"), SourceStartup, "")
	if err := End(f.st, paneOf(t, "p1"), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := ByID(f.st.DB, id); err != nil || !ok || got.Open {
		t.Errorf("ByID of an ended agent = %+v, %v, %v; want found and not open", got, ok, err)
	}
}

// An agent that ends and comes back (a resume of its conversation,
// restore, the check finding its harness) holds no token: the one it held
// before it ended stays dead. It gets a new one when wisp gives it one.
func TestAReopenedAgentHoldsNoToken(t *testing.T) {
	for _, reopen := range []struct {
		name   string
		source string
	}{
		{"a resume", SourceResume},
		{"restore", SourceRestore},
		{"the check", SourceCheck},
	} {
		t.Run(reopen.name, func(t *testing.T) {
			f := newFixture(t)
			f.register(t, paneOf(t, "p1"), "%1", "@1")
			id := f.start(t, paneOf(t, "p1"), SourceStartup, "S")
			f.converse(t, id, "S", "")
			if err := SetTokenHash(f.st.DB, id, sha256.Sum256([]byte("old"))); err != nil {
				t.Fatal(err)
			}
			if err := End(f.st, paneOf(t, "p1"), time.Now()); err != nil {
				t.Fatal(err)
			}
			if got := f.start(t, paneOf(t, "p1"), reopen.source, "S"); got != id {
				t.Fatalf("%s gave agent %s, want %s reopened", reopen.name, got, id)
			}
			if a, _, _ := ByID(f.st.DB, id); !a.Open || a.HasToken {
				t.Errorf("the reopened agent = %+v, want open and holding no token", a)
			}
		})
	}
}

// StartWithToken starts the agent and stores its token's hash at once; a
// token that can't be made leaves no agent started.
func TestStartWithTokenIsOneStep(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	hash := sha256.Sum256([]byte("new"))
	var gave ID
	id, err := StartWithToken(f.st, paneOf(t, "p1"), f.taskID, "claude", SourceStartup, "", func(id ID) ([32]byte, error) {
		gave = id
		return hash, nil
	})
	if err != nil || id != gave {
		t.Fatalf("StartWithToken = %s, %v; the token was for %s", id, err, gave)
	}
	if a, _, _ := ByID(f.st.DB, id); !a.Open || a.TokenHash != hash {
		t.Errorf("the agent = %+v, want open, holding the token", a)
	}

	_, err = StartWithToken(f.st, paneOf(t, "p1"), f.taskID, "claude", SourceStartup, "", func(ID) ([32]byte, error) {
		return [32]byte{}, errors.New("no randomness")
	})
	if err == nil {
		t.Fatal("StartWithToken with no token succeeded")
	}
	if got := f.current(t, paneOf(t, "p1")); got != id {
		t.Errorf("the pane's agent = %s, want %s still: a start whose token failed changes nothing", got, id)
	}
}

// SetFirstTokenHash gives an open agent its first token, and never
// replaces one it holds.
func TestSetFirstTokenHashKeepsATokenTheAgentHolds(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	id := f.start(t, paneOf(t, "p1"), SourceStartup, "")
	first, second := sha256.Sum256([]byte("one")), sha256.Sum256([]byte("two"))
	if ok, err := SetFirstTokenHash(f.st.DB, id, first); !ok || err != nil {
		t.Fatalf("the first token: %v, %v", ok, err)
	}
	if ok, err := SetFirstTokenHash(f.st.DB, id, second); ok || err != nil {
		t.Errorf("a second token: %v, %v; want it refused", ok, err)
	}
	if a, _, _ := ByID(f.st.DB, id); a.TokenHash != first {
		t.Error("the agent's first token no longer matches")
	}
}

// startIn starts the pane's agent in a transaction of its own, as of at.
func (f *fixture) startIn(t *testing.T, paneID pane.ID, source, sessionID string, at time.Time) (ID, bool) {
	t.Helper()
	tx, err := f.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	id, applies, err := StartIn(tx, paneID, f.taskID, "claude", source, sessionID, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return id, applies
}

// startedAt reads an agent's started_at.
func (f *fixture) startedAt(t *testing.T, id ID) string {
	t.Helper()
	var at string
	if err := f.st.DB.QueryRow(`SELECT started_at FROM agent WHERE id = ?`, string(id)).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

// A start as of a time stamps the agent it begins and the one it ends with
// that time, not with now.
func TestStartInStampsItsTime(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	t1 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	first, applies := f.startIn(t, paneOf(t, "p1"), SourceStartup, "", t1)
	if !applies || f.startedAt(t, first) != sqlite.Stamp(t1) {
		t.Fatalf("a start at t1: applies %v, started_at %s; want it to apply, at %s", applies, f.startedAt(t, first), sqlite.Stamp(t1))
	}
	t2 := t1.Add(time.Minute)
	second, applies := f.startIn(t, paneOf(t, "p1"), SourceStartup, "", t2)
	if !applies || second == first {
		t.Fatalf("a fresh start at t2: agent %s, applies %v; want a new one", second, applies)
	}
	if at, _ := f.ended(t, first); at != sqlite.Stamp(t2) {
		t.Errorf("the first agent ended at %q, want %s", at, sqlite.Stamp(t2))
	}
}

// A start older than the pane's open agent keeps that agent, ends nothing,
// and the change it came with doesn't apply: a late SessionStart can't end
// an agent that started after it.
func TestALateStartKeepsTheNewerAgent(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	t2 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	newer, _ := f.startIn(t, paneOf(t, "p1"), SourceStartup, "", t2)
	for _, source := range []string{SourceStartup, SourceHook, SourceClear, SourceResume} {
		got, applies := f.startIn(t, paneOf(t, "p1"), source, "S", t2.Add(-time.Second))
		if got != newer || applies {
			t.Errorf("a %s start before the open agent: agent %s, applies %v; want %s kept, not applying", source, got, applies, newer)
		}
	}
	if got := f.current(t, paneOf(t, "p1")); got != newer {
		t.Errorf("the pane's agent = %s, want %s still open", got, newer)
	}
}

// In a pane whose last agent ended after a start, the start begins
// nothing: a late hook makes no agent that nothing will end.
func TestALateStartInAPaneWhoseAgentEndedSinceStartsNone(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	t1 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	f.startIn(t, paneOf(t, "p1"), SourceStartup, "", t1)
	tx, err := f.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := EndIn(tx, paneOf(t, "p1"), t1.Add(2*time.Second), t1.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{SourceHook, SourceClear, SourceCompact, SourceStartup} {
		if got, applies := f.startIn(t, paneOf(t, "p1"), source, "", t1.Add(time.Second)); got != "" || applies {
			t.Errorf("a late %s start: agent %q, applies %v; want none", source, got, applies)
		}
	}
	if got := f.current(t, paneOf(t, "p1")); got != "" {
		t.Errorf("the pane's agent = %s, want none", got)
	}
	// One after the end starts one, as a hook in an empty pane does.
	if got, applies := f.startIn(t, paneOf(t, "p1"), SourceHook, "", t1.Add(3*time.Second)); got == "" || !applies {
		t.Errorf("a start after the end: agent %q, applies %v; want a new one", got, applies)
	}
}

// A start with no time is now, as Start's is: it always applies.
func TestAStartWithNoTimeIsNow(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	future := time.Now().Add(time.Hour)
	ahead, _ := f.startIn(t, paneOf(t, "p1"), SourceStartup, "", future) // a clock that ran ahead
	got, applies := f.startIn(t, paneOf(t, "p1"), SourceHook, "", time.Time{})
	if got != ahead || !applies {
		t.Errorf("a hook with no time: agent %s, applies %v; want %s kept, applying", got, applies, ahead)
	}
}

// EndIn ends only an agent started by startedBy, and stamps it endedAt.
func TestEndInStampsItsTime(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneOf(t, "p1"), "%1", "@1")
	t1 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	id, _ := f.startIn(t, paneOf(t, "p1"), SourceStartup, "", t1)
	end := func(startedBy, endedAt time.Time) {
		t.Helper()
		tx, err := f.st.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := EndIn(tx, paneOf(t, "p1"), startedBy, endedAt); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	end(t1.Add(-time.Second), t1.Add(-time.Second)) // a SessionEnd from before it started
	if f.current(t, paneOf(t, "p1")) != id {
		t.Fatalf("a late end ended the agent that started after it")
	}
	end(t1.Add(time.Second), t1.Add(time.Second))
	if at, _ := f.ended(t, id); at != sqlite.Stamp(t1.Add(time.Second)) {
		t.Errorf("ended_at = %q, want %s", at, sqlite.Stamp(t1.Add(time.Second)))
	}
}
