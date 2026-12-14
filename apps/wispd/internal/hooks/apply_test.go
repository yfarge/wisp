package hooks

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/client/spool"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// The fixture's task feat has a session, feat, on wispd's tmux server,
// tmuxSocket. Its pane %1 is tagged featPane; %2 is a pane of it wisp
// hasn't tagged yet.
const tmuxSocket = "/tmp/tmux-501/wisp-test"

var (
	featID   = qidtest.ID[qid.Task](1)
	featPane = qidtest.ID[qid.Pane](1)
	// base is when the fixture's hooks run, a second apart.
	base = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
)

func at(n int) time.Time { return base.Add(time.Duration(n) * time.Second) }

type fixture struct {
	t      *testing.T
	d      Deps
	st     *sqlite.Store
	mu     sync.Mutex
	panes  map[string]tmux.Pane
	tagged []string          // the tmux panes wispd tagged
	icons  map[string]string // window: the icon set last
	woken  int               // dispatcher wakes
	logs   []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fixture{t: t, st: st, icons: map[string]string{}}
	f.exec(`INSERT INTO task (id, display_id, name, folder, about, created_at) VALUES (?, ?, 'feat', '/t/feat', 'Ship it · then rest', ?)`,
		string(featID), featID.DisplayID(), sqlite.Now())
	f.exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'feat')`, string(featID), string(featID))
	f.panes = map[string]tmux.Pane{
		"%1": {ID: "%1", PID: 100, Window: "@1", Session: "feat", WsPane: string(featPane), WsSession: string(featID), Socket: tmuxSocket},
		"%2": {ID: "%2", PID: 200, Window: "@1", Session: "feat", WsSession: string(featID), Socket: tmuxSocket},
	}
	f.d = Deps{
		Store: st,
		Now:   func() time.Time { return at(60) },
		Logf: func(format string, args ...any) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.logs = append(f.logs, fmt.Sprintf(format, args...))
		},
		Pane: func(target string) (tmux.Pane, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			p, ok := f.panes[target]
			if !ok {
				return tmux.Pane{}, fmt.Errorf("tmux pane %s: can't find pane", target)
			}
			return p, nil
		},
		TagPane: func(target, id string) (string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			p := f.panes[target]
			if p.WsPane == "" {
				p.WsPane = id
				f.panes[target] = p
				f.tagged = append(f.tagged, target)
			}
			return p.WsPane, nil
		},
		SetIcon: func(window, icon string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.icons[window] = icon
			return nil
		},
		Wake: func() { f.mu.Lock(); f.woken++; f.mu.Unlock() },
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("wispd's log:\n%s", strings.Join(f.logs, "\n"))
		}
	})
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.st.DB.Exec(q, args...); err != nil {
		f.t.Fatal(err)
	}
}

// payload is a recorded hook payload from testdata, with set's fields
// changed.
func payload(t *testing.T, file string, set map[string]any) json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for k, v := range set {
		m[k] = v
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var files = map[string]string{
	"SessionStart": "session-start.json", "UserPromptSubmit": "user-prompt-submit.json", "Stop": "stop.json",
	"SessionEnd": "session-end.json", "CwdChanged": "cwd-changed.json", "Notification": "notification.json",
}

// env is the envelope of a Claude hook in tmux pane target, run at when,
// as the hook sends it: the pane's tags as it read them.
func (f *fixture) env(target, event string, when time.Time, set map[string]any) wire.HookEnvelope {
	f.t.Helper()
	e, err := wire.NewEnvelope("claude", event, payload(f.t, files[event], set), when)
	if err != nil {
		f.t.Fatal(err)
	}
	e.Pane, e.TmuxSocket = target, tmuxSocket
	f.mu.Lock()
	e.WsPane = f.panes[target].WsPane
	f.mu.Unlock()
	return e
}

// post applies a posted envelope and the work after its answer.
func (f *fixture) post(e wire.HookEnvelope, req Request) wire.HookAnswer {
	f.t.Helper()
	ans, after, err := Apply(context.Background(), f.d, e, req)
	if err != nil {
		f.t.Fatalf("Apply %s: %v", e.Event, err)
	}
	after()
	return ans
}

// hook posts a Claude hook in target at when, with no token.
func (f *fixture) hook(target, event string, when time.Time, set map[string]any) wire.HookAnswer {
	f.t.Helper()
	return f.post(f.env(target, event, when, set), Request{})
}

// replay applies spooled envelopes.
func (f *fixture) replay(envs ...wire.HookEnvelope) {
	f.t.Helper()
	if err := ApplyAll(context.Background(), f.d, envs); err != nil {
		f.t.Fatalf("ApplyAll: %v", err)
	}
}

// paneID is the pane id of a tmux pane, as tagged now.
func (f *fixture) paneID(target string) pane.ID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return pane.ID(f.panes[target].WsPane)
}

// open is the open agent of a tmux pane, "" for none.
func (f *fixture) open(target string) agent.ID {
	f.t.Helper()
	id, ok, err := agent.Current(f.st, f.paneID(target))
	if err != nil {
		f.t.Fatal(err)
	}
	if !ok {
		return ""
	}
	return id
}

// status is a tmux pane's status.
func (f *fixture) status(target string) status.Status {
	f.t.Helper()
	p, err := status.Get(f.st, f.paneID(target))
	if err != nil {
		f.t.Fatal(err)
	}
	if p == nil {
		return status.None
	}
	return p.Status
}

// value reads one value from the store.
func (f *fixture) value(q string, args ...any) string {
	f.t.Helper()
	var v sql.NullString
	if err := f.st.DB.QueryRow(q, args...).Scan(&v); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return v.String
}

// events is the log's events of typ, in seq order.
func (f *fixture) events(typ string) []log.Envelope {
	f.t.Helper()
	all, err := log.After(f.st.DB, 0, 1000)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []log.Envelope
	for _, e := range all {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

// startAgent starts %1's agent as a SessionStart at when, and returns it.
func (f *fixture) startAgent(when time.Time, source string) agent.ID {
	f.t.Helper()
	f.hook("%1", "SessionStart", when, map[string]any{"source": source})
	id := f.open("%1")
	if id == "" {
		f.t.Fatalf("a %s SessionStart started no agent", source)
	}
	return id
}

// A pane's agent follows Claude's SessionStart: /clear and compaction keep
// it, a fresh start ends it and begins another.
func TestSessionStartKeepsOrReplacesThePanesAgent(t *testing.T) {
	f := newFixture(t)
	first := f.startAgent(at(0), "startup")
	f.hook("%1", "SessionStart", at(1), map[string]any{"source": "clear"})
	f.hook("%1", "SessionStart", at(2), map[string]any{"source": "compact"})
	if got := f.open("%1"); got != first {
		t.Errorf("after /clear and compaction, the pane's agent = %q, want %s", got, first)
	}
	second := f.startAgent(at(3), "startup")
	if second == first {
		t.Errorf("after a fresh start, the pane's agent = %s, want a new one", second)
	}
	if got := f.value(`SELECT ended_at FROM agent WHERE id = ?`, string(first)); got != sqlite.Stamp(at(3)) {
		t.Errorf("the first agent ended at %q, want the fresh start's time", got)
	}
	if got := f.status("%1"); got != status.Idle {
		t.Errorf("after SessionStart, status = %q, want idle", got)
	}
}

// A hook in a pane with no agent starts one, named by its harness.
func TestAHookInAPaneWithNoAgentStartsOne(t *testing.T) {
	f := newFixture(t)
	f.hook("%1", "UserPromptSubmit", at(0), nil)
	if f.open("%1") == "" || f.status("%1") != status.Working {
		t.Errorf("after a prompt, agent %q with status %q; want an agent working", f.open("%1"), f.status("%1"))
	}
	if got := f.value(`SELECT harness FROM agent WHERE id = ?`, string(f.open("%1"))); got != "claude" {
		t.Errorf("harness = %q, want claude", got)
	}
}

// Quitting Claude ends its agent, keeping its resume record; /clear's and
// /resume's SessionEnd don't, since the same agent goes on.
func TestSessionEndEndsTheAgentButClearAndResumeDoNot(t *testing.T) {
	f := newFixture(t)
	id := f.startAgent(at(0), "startup")
	f.exec(`UPDATE agent SET resume_command = '["claude","--resume","C"]' WHERE id = ?`, string(id))
	f.hook("%1", "SessionEnd", at(1), map[string]any{"reason": "clear"})
	f.hook("%1", "SessionEnd", at(2), map[string]any{"reason": "resume"})
	if got := f.open("%1"); got != id {
		t.Fatalf("after /clear's and /resume's SessionEnd, the pane's agent = %q, want %s open", got, id)
	}
	f.hook("%1", "SessionEnd", at(3), map[string]any{"reason": "prompt_input_exit"})
	if got := f.open("%1"); got != "" {
		t.Errorf("after quitting, the pane's agent = %s, want none", got)
	}
	if got := f.value(`SELECT ended_at || ' ' || resume_command FROM agent WHERE id = ?`, string(id)); got != sqlite.Stamp(at(3))+` ["claude","--resume","C"]` {
		t.Errorf("the quit agent: %q, want it ended at the hook's time with its resume record", got)
	}
}

// You quit Claude in one pane and resume its conversation in another: it's
// the same agent, now in the other pane. wispd tags the new pane, as the
// hook did.
func TestResumeInAnotherPaneReopensTheQuitAgent(t *testing.T) {
	f := newFixture(t)
	id := f.startAgent(at(0), "startup")
	f.hook("%1", "UserPromptSubmit", at(1), nil)
	f.hook("%1", "SessionEnd", at(2), nil)

	f.hook("%2", "SessionStart", at(3), map[string]any{"source": "resume"})
	if len(f.tagged) != 1 || f.tagged[0] != "%2" {
		t.Fatalf("wispd tagged %v, want %%2", f.tagged)
	}
	if got := f.open("%2"); got != id {
		t.Errorf("after resuming in %%2, its agent = %q, want %s", got, id)
	}
}

// /resume of an older conversation: its title shows at once, read from
// its transcript once the hook has its answer.
func TestSessionStartReadsTheResumedConversationsTitle(t *testing.T) {
	f := newFixture(t)
	path, err := filepath.Abs(filepath.Join("testdata", "transcript.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	e := f.env("%1", "SessionStart", at(0), map[string]any{"source": "resume", "session_id": "B", "transcript_path": path})
	_, after, err := Apply(context.Background(), f.d, e, Request{})
	if err != nil {
		t.Fatal(err)
	}
	name := `SELECT COALESCE(c.name, '') FROM conversation c JOIN agent a ON a.id = c.agent_id WHERE a.pane_id = ? AND c.session_id = 'B'`
	if got := f.value(name, string(featPane)); got != "" {
		t.Errorf("the title was read before the answer: %q", got)
	}
	after()
	if got := f.value(name, string(featPane)); got != "Older work" {
		t.Errorf("title = %q, want Older work", got)
	}
}

// SessionStart records how to resume the conversation from the agent's
// process the hook found, which the envelope carries: by the time a
// spooled one applies, that process may be gone.
func TestASpooledHookWhoseProcessesAreGoneApplies(t *testing.T) {
	f := newFixture(t)
	e := f.env("%1", "SessionStart", at(0), nil)
	e.Owner = &wire.HookOwner{PID: 4242, Started: "Sun Dec 13 12:00:00 2026", Args: []string{"claude", "--model", "opus", "fix it"}}
	f.replay(e)
	if f.open("%1") == "" {
		t.Fatal("the spooled SessionStart started no agent")
	}
	got := f.value(`SELECT resume_command || ' ' || resume_cwd || ' ' || owner_pid || ' ' || owner_started FROM agent WHERE id = ?`, string(f.open("%1")))
	if want := `["claude","--resume","C","--model","opus"] /t/feat/backend 4242 Sun Dec 13 12:00:00 2026`; got != want {
		t.Errorf("resume record = %q, want %q", got, want)
	}
}

// CwdChanged keeps the folder of the agent's resume command current.
func TestCwdChangedKeepsTheResumeFolderCurrent(t *testing.T) {
	f := newFixture(t)
	e := f.env("%1", "SessionStart", at(0), nil)
	e.Owner = &wire.HookOwner{PID: 4242, Args: []string{"claude"}}
	f.post(e, Request{})
	f.hook("%1", "CwdChanged", at(1), nil)
	if got := f.value(`SELECT resume_cwd FROM agent WHERE id = ?`, string(f.open("%1"))); got != "/t/feat/frontend" {
		t.Errorf("resume_cwd = %q, want the new folder", got)
	}
}

// lastChange is the newest status.changed's payload.
func (f *fixture) lastChange() status.ChangedPayload {
	f.t.Helper()
	var raw string
	if err := f.st.DB.QueryRow(`SELECT payload FROM event WHERE type = ? ORDER BY seq DESC LIMIT 1`, status.Changed).Scan(&raw); err != nil {
		f.t.Fatal(err)
	}
	var c status.ChangedPayload
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		f.t.Fatal(err)
	}
	return c
}

// A turn that ends in a pane you aren't looking at is done, and asks for a
// note: its status.changed says so, for notify's consumer to schedule;
// the hook schedules nothing itself (F11). One you watched finish is
// idle, which owes nothing.
func TestAStopNotifiesUnlessYouWatchedItFinish(t *testing.T) {
	f := newFixture(t)
	f.startAgent(at(0), "startup")
	f.hook("%1", "UserPromptSubmit", at(1), nil)
	f.hook("%1", "Stop", at(2), nil)
	if got := f.status("%1"); got != status.Done {
		t.Errorf("status = %q, want done", got)
	}
	if c := f.lastChange(); c.To != status.Done || !c.Notify {
		t.Errorf("status.changed = %+v, want to done, asking for a note", c)
	}
	if n := f.value(`SELECT COUNT(*) FROM pending_notification`); n != "0" {
		t.Errorf("pending notes %s, want none: only the consumer schedules", n)
	}
	if f.icons["@1"] == "" {
		t.Error("the window's icon wasn't redrawn")
	}

	f.mu.Lock()
	p := f.panes["%1"]
	p.Looking = true
	f.panes["%1"] = p
	f.mu.Unlock()
	f.hook("%1", "UserPromptSubmit", at(3), nil)
	f.hook("%1", "Stop", at(4), nil)
	if got := f.status("%1"); got != status.Idle {
		t.Errorf("a turn you watched finish: status = %q, want idle", got)
	}
	if c := f.lastChange(); c.To != status.Idle {
		t.Errorf("status.changed = %+v, want to idle, which owes nothing", c)
	}
}

// A pane tagged before migration 16 holds its display id: its hooks still
// record its status.
func TestAHookInAPaneTaggedBefore16RecordsItsStatus(t *testing.T) {
	f := newFixture(t)
	f.startAgent(at(0), "startup")
	f.mu.Lock()
	p := f.panes["%1"]
	p.WsPane, p.WsSession = featPane.DisplayID(), featID.DisplayID()
	f.panes["%1"] = p
	f.mu.Unlock()
	f.hook("%1", "Notification", at(1), nil)
	got, err := status.Get(f.st, featPane)
	if err != nil || got == nil || got.Status != status.NeedsYou || got.Reason != status.ReasonApproval {
		t.Errorf("status = %+v, %v; want needs you (approval)", got, err)
	}
}

// answerOf reads a UserPromptSubmit answer: the title it sets and the
// context it adds, "" for none.
func answerOf(t *testing.T, ans wire.HookAnswer) (title, context string) {
	t.Helper()
	if ans.Stdout == "" {
		return "", ""
	}
	if !strings.HasSuffix(ans.Stdout, "\n") {
		t.Errorf("the answer %q doesn't end its line", ans.Stdout)
	}
	var a struct {
		Specific struct {
			Event   string `json:"hookEventName"`
			Title   string `json:"sessionTitle"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(ans.Stdout), &a); err != nil || a.Specific.Event != "UserPromptSubmit" {
		t.Fatalf("the hook answered %q", ans.Stdout)
	}
	return a.Specific.Title, a.Specific.Context
}

// The first message of a conversation reminds its agent to name it, and
// the next says nothing.
func TestUserPromptSubmitAnswersWithTheTitleReminder(t *testing.T) {
	f := newFixture(t)
	f.startAgent(at(0), "startup")
	_, first := answerOf(t, f.hook("%1", "UserPromptSubmit", at(1), nil))
	if !strings.Contains(first, `wisp title "<name>"`) {
		t.Errorf("first message's answer = %q, want the reminder", first)
	}
	if title, again := answerOf(t, f.hook("%1", "UserPromptSubmit", at(2), nil)); title != "" || again != "" {
		t.Errorf("second message's answer = %q %q, want none", title, again)
	}
}

// A name the agent asked for is set with the user's next message.
func TestUserPromptSubmitSetsTheAskedTitle(t *testing.T) {
	f := newFixture(t)
	id := f.startAgent(at(0), "startup")
	f.exec(`UPDATE conversation SET name_pending = 'Notification layout' WHERE agent_id = ?`, string(id))
	if title, _ := answerOf(t, f.hook("%1", "UserPromptSubmit", at(1), nil)); title != "Notification layout" {
		t.Errorf("title = %q, want Notification layout", title)
	}
	if got := f.value(`SELECT COALESCE(name, '') || '|' || COALESCE(name_pending, '') FROM conversation WHERE agent_id = ?`, string(id)); got != "Notification layout|" {
		t.Errorf("conversation's name|pending = %q", got)
	}
}

// A spooled UserPromptSubmit has nobody to answer: it changes no title
// state, so the next message still gets its reminder.
func TestASpooledUserPromptSubmitGetsNoTitleAnswer(t *testing.T) {
	f := newFixture(t)
	f.startAgent(at(0), "startup")
	f.replay(f.env("%1", "UserPromptSubmit", at(1), nil))
	if f.status("%1") != status.Working {
		t.Fatalf("the spooled prompt's status = %q, want working", f.status("%1"))
	}
	if _, ctx := answerOf(t, f.hook("%1", "UserPromptSubmit", at(2), nil)); ctx == "" {
		t.Error("after a spooled prompt, the next message got no reminder")
	}
}

// A prompt starts a turn and Stop ends it: each is an event of the pane's
// agent, at the hook's time.
func TestUserPromptSubmitRecordsTurnStarted(t *testing.T) {
	f := newFixture(t)
	id := f.startAgent(at(0), "startup")
	f.hook("%1", "UserPromptSubmit", at(1), nil)
	checkTurn(t, f.events(turn.Started), id, at(1))
}

func TestStopRecordsTurnEnded(t *testing.T) {
	f := newFixture(t)
	id := f.startAgent(at(0), "startup")
	f.hook("%1", "UserPromptSubmit", at(1), nil)
	f.hook("%1", "Stop", at(2), nil)
	checkTurn(t, f.events(turn.Ended), id, at(2))
}

func checkTurn(t *testing.T, got []log.Envelope, id agent.ID, when time.Time) {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("events = %d, want 1", len(got))
	}
	var tr turn.Turn
	if err := json.Unmarshal(got[0].Payload, &tr); err != nil {
		t.Fatal(err)
	}
	if want := (turn.Turn{AgentID: id, PaneID: featPane, SessionID: "C"}); tr != want {
		t.Errorf("payload = %+v, want %+v", tr, want)
	}
	if !got[0].ProducedAt.Equal(when) {
		t.Errorf("produced at %v, want the hook's time %v", got[0].ProducedAt, when)
	}
	want := log.Source{Kind: "agent", AgentID: string(id), TaskID: string(featID), Task: "feat", Pane: string(featPane)}
	if got[0].Source != want {
		t.Errorf("source = %+v, want the envelope's actor %+v", got[0].Source, want)
	}
}

// A hook's status change names its agent, task and pane as its source.
func TestAHooksStatusChangeNamesItsActor(t *testing.T) {
	f := newFixture(t)
	id := f.startAgent(at(0), "startup")
	got := f.events(status.Changed)
	if len(got) != 1 {
		t.Fatalf("status.changed events = %d, want 1", len(got))
	}
	want := log.Source{Kind: "agent", AgentID: string(id), TaskID: string(featID), Task: "feat", Pane: string(featPane)}
	if got[0].Source != want {
		t.Errorf("source = %+v, want %+v", got[0].Source, want)
	}
	if f.woken == 0 {
		t.Error("the dispatcher wasn't woken after the commit")
	}
}

// An envelope applies once: posted twice, or posted and then replayed from
// the spool, its second copy changes nothing.
func TestTheSameEnvelopeAppliesOnce(t *testing.T) {
	f := newFixture(t)
	f.startAgent(at(0), "startup")
	e := f.env("%1", "UserPromptSubmit", at(1), nil)
	if _, ctx := answerOf(t, f.post(e, Request{})); ctx == "" {
		t.Fatal("the first copy got no answer")
	}
	if ans := f.post(e, Request{}); ans.Stdout != "" {
		t.Errorf("the second copy answered %q", ans.Stdout)
	}
	f.replay(e)
	if n := len(f.events(turn.Started)); n != 1 {
		t.Errorf("turn.started events = %d, want 1", n)
	}
	if n := len(f.events(status.Changed)); n != 2 {
		t.Errorf("status.changed events = %d, want idle's and working's", n)
	}
}

// A Stop from the spool, older than the end of the pane's last agent,
// starts no agent: nothing would end it.
func TestALateStopInAPaneWithNoAgentStartsNone(t *testing.T) {
	f := newFixture(t)
	f.startAgent(at(0), "startup")
	late := f.env("%1", "Stop", at(2), nil)
	f.hook("%1", "SessionEnd", at(3), nil)
	f.replay(late)
	if got := f.open("%1"); got != "" {
		t.Errorf("the late Stop started agent %s", got)
	}
	if n := len(f.events(turn.Ended)); n != 0 {
		t.Errorf("turn.ended events = %d, want none", n)
	}
}

// A SessionStart from the spool, older than the pane's open agent, keeps
// that agent: a late start doesn't end the newer one.
func TestALateStartupDoesntEndANewerAgent(t *testing.T) {
	f := newFixture(t)
	late := f.env("%1", "SessionStart", at(1), nil)
	newer := f.startAgent(at(2), "startup")
	f.replay(late)
	if got := f.open("%1"); got != newer {
		t.Errorf("after the late startup, the pane's agent = %s, want %s", got, newer)
	}
	if n := f.value(`SELECT COUNT(*) FROM agent`); n != "1" {
		t.Errorf("agents = %s, want 1", n)
	}
}

// /clear's SessionEnd clears the status but keeps the agent. A prompt from
// before it, replayed, brings no status back.
func TestALateHookAfterAClearBringsNoStatusBack(t *testing.T) {
	f := newFixture(t)
	f.startAgent(at(0), "startup")
	late := f.env("%1", "UserPromptSubmit", at(1), nil)
	f.hook("%1", "SessionEnd", at(2), map[string]any{"reason": "clear"})
	f.replay(late)
	if got := f.status("%1"); got != status.None {
		t.Errorf("status = %q, want none", got)
	}
}

// issue gives %1's open agent a token, as wisp agent's start does.
func (f *fixture) issue(id agent.ID) string {
	f.t.Helper()
	tok, hash, err := agentcaller.Issue(string(id), rand.Reader)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := agent.SetTokenHash(f.st.DB, id, hash); err != nil {
		f.t.Fatal(err)
	}
	return tok
}

// A Claude wisp agent started holds its agent's token. Its SessionStart,
// whatever Claude's source, keeps that agent while it's the pane's: posted,
// when the request's token holds; replayed, when the envelope names it.
func TestASessionStartKeepsTheAgentItsCallerHolds(t *testing.T) {
	f := newFixture(t)
	id := f.startAgent(at(0), "resume")
	tok := f.issue(id)

	e := f.env("%1", "SessionStart", at(1), nil)
	f.post(e, Request{Claim: agentcaller.ClaimOf(tok)})
	if got := f.open("%1"); got != id {
		t.Fatalf("a posted startup with the agent's token: agent = %s, want %s kept", got, id)
	}
	forged, _, _ := agentcaller.Issue(string(id), rand.Reader)
	f.post(f.env("%1", "SessionStart", at(2), nil), Request{Claim: agentcaller.ClaimOf(forged)})
	if got := f.open("%1"); got == id {
		t.Fatal("a token that doesn't hold kept the agent")
	}

	kept := f.open("%1")
	replayed := f.env("%1", "SessionStart", at(3), nil)
	replayed.Agent = string(kept)
	f.replay(replayed)
	if got := f.open("%1"); got != kept {
		t.Errorf("a replayed startup naming the agent: agent = %s, want %s kept", got, kept)
	}
}

// A posted SessionStart judges the tokens Claude's env file holds, by
// their agent ids and hashes, against the pane's agent after it: the
// answer names those that don't hold.
func TestAPostedSessionStartJudgesTheHeldTokens(t *testing.T) {
	f := newFixture(t)
	old := f.startAgent(at(0), "startup")
	dead := f.issue(old)
	held := func(toks ...string) []agentcaller.HeldToken {
		var out []agentcaller.HeldToken
		for _, tok := range toks {
			h, _ := agentcaller.HeldOf(tok)
			out = append(out, h)
		}
		return out
	}
	ans := f.post(f.env("%1", "SessionStart", at(1), nil), Request{Held: held(dead)})
	if ans.Tokens == nil || len(ans.Tokens.Dead) != 1 || ans.Tokens.Dead[0] != 0 {
		t.Fatalf("after a fresh start, the answer's tokens = %+v, want the old agent's dead", ans.Tokens)
	}
	live := f.issue(f.open("%1"))
	ans = f.post(f.env("%1", "SessionStart", at(2), map[string]any{"source": "clear"}), Request{Held: held(dead, live)})
	if ans.Tokens == nil || len(ans.Tokens.Dead) != 1 || ans.Tokens.Dead[0] != 0 {
		t.Errorf("after /clear, the answer's tokens = %+v, want only the first dead", ans.Tokens)
	}
	// A subagent's SessionStart (its hooks carry an agent_id) records no
	// agent, so it judges nothing.
	if ans := f.post(f.env("%1", "SessionStart", at(3), map[string]any{"agent_id": "sub-1", "agent_type": "Explore"}), Request{Held: held(dead)}); ans.Tokens != nil {
		t.Errorf("a subagent's answer judged the tokens: %+v", ans.Tokens)
	}
}

// A replayed SessionStart has nobody to give a token to: it judges no
// tokens, and changes no agent's hash.
func TestAReplayedSessionStartIssuesNoToken(t *testing.T) {
	f := newFixture(t)
	id := f.startAgent(at(0), "startup")
	f.issue(id)
	before := f.value(`SELECT token_hash FROM agent WHERE id = ?`, string(id))
	e := f.env("%1", "SessionStart", at(1), map[string]any{"source": "clear"})
	f.replay(e)
	if got := f.value(`SELECT token_hash FROM agent WHERE id = ?`, string(id)); got != before {
		t.Errorf("the replay changed the agent's hash")
	}
	if n := f.value(`SELECT COUNT(*) FROM agent WHERE token_hash IS NOT NULL`); n != "1" {
		t.Errorf("agents with a token = %s, want 1", n)
	}
}

// A pane id means something only on its tmux server: a hook from another
// server changes no pane. A spooled hook applies to a %N only while it
// carries the pane tag the hook read: tmux hands %N out again.
func TestAHookChangesOnlyThePaneItCameFrom(t *testing.T) {
	f := newFixture(t)
	other := f.env("%1", "UserPromptSubmit", at(0), nil)
	other.TmuxSocket = "/tmp/tmux-501/other"
	f.post(other, Request{})
	if f.open("%1") != "" {
		t.Fatal("a hook from another tmux server started an agent")
	}

	retagged := f.env("%1", "UserPromptSubmit", at(1), nil)
	retagged.WsPane = string(qidtest.ID[qid.Pane](7))
	untagged := f.env("%2", "UserPromptSubmit", at(2), nil)
	f.replay(retagged, untagged)
	if f.open("%1") != "" || len(f.tagged) != 0 {
		t.Errorf("spooled hooks from a pane that isn't the one they read: agent %q, tagged %v", f.open("%1"), f.tagged)
	}
}

// One envelope that can't apply doesn't hold the spool up: it is logged,
// once for each error however many share it, and counts as applied. The
// envelopes after it apply.
func TestApplyAllCountsAFailingEnvelopeAsApplied(t *testing.T) {
	f := newFixture(t)
	bad := []wire.HookEnvelope{f.env("%1", "Stop", at(0), nil), f.env("%1", "Stop", at(1), nil)}
	for i := range bad {
		bad[i].Payload = json.RawMessage(`{"session_id":7}`)
	}
	good := f.env("%1", "UserPromptSubmit", at(2), nil)
	f.replay(bad[0], bad[1], good)
	if f.status("%1") != status.Working {
		t.Errorf("the envelope after two bad ones didn't apply: status %q", f.status("%1"))
	}
	for _, e := range bad {
		if ok, _ := turn.Applied(f.st.DB, e.ID); !ok {
			t.Errorf("bad envelope %s isn't in the inbox", e.ID)
		}
	}
	logged := 0
	for _, line := range f.logs {
		if strings.Contains(line, "session_id") {
			logged++
		}
	}
	if logged != 1 {
		t.Errorf("the shared error was logged %d times, want once:\n%s", logged, strings.Join(f.logs, "\n"))
	}
}

// A store that can't be written fails every envelope: ApplyAll returns
// its error, so the spool keeps the batch.
func TestApplyAllReturnsAStoreThatFails(t *testing.T) {
	f := newFixture(t)
	e := f.env("%1", "UserPromptSubmit", at(0), nil)
	if err := f.st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ApplyAll(context.Background(), f.d, []wire.HookEnvelope{e}); err == nil {
		t.Error("ApplyAll with a closed store returned nil")
	}
}

// An envelope older than the inbox keeps ids can't be told from one
// applied already: it is dropped, with a line in the log.
func TestAnEnvelopeOlderThanAWeekIsDropped(t *testing.T) {
	f := newFixture(t)
	e := f.env("%1", "UserPromptSubmit", at(60).Add(-MaxAge-time.Second), nil)
	f.replay(e)
	if f.open("%1") != "" {
		t.Error("a week-old envelope applied")
	}
	if !strings.Contains(strings.Join(f.logs, "\n"), e.ID) {
		t.Errorf("the log doesn't name the dropped envelope:\n%s", strings.Join(f.logs, "\n"))
	}
}

// wispd applies Claude's hooks only, until wisp's own pane hooks post.
func TestApplyRefusesAnotherHarness(t *testing.T) {
	f := newFixture(t)
	e, err := wire.NewEnvelope("other", "Stop", []byte(`{}`), at(0))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = Apply(context.Background(), f.d, e, Request{})
	if errs.CodeOf(err) != errs.Usage {
		t.Errorf("Apply of another harness's envelope = %v, want a usage error", err)
	}
}

// A pane whose Claude was running when it died: its agent never ended.
// Resuming its conversation in another pane reopens it there.
func TestAGonePanesAgentIsReopenedByAResumeInAnotherPane(t *testing.T) {
	f := newFixture(t)
	id := f.startAgent(at(0), "startup")
	f.hook("%1", "SessionEnd", at(1), nil)
	f.mu.Lock()
	delete(f.panes, "%1")
	f.mu.Unlock()
	f.hook("%2", "SessionStart", at(2), map[string]any{"source": "resume"})
	if got := f.open("%2"); got != id {
		t.Errorf("after resuming in %%2, its agent = %q, want %s", got, id)
	}
}

// Quitting Claude in a pane tagged before migration 16, whose tag holds
// its display id, ends its agent.
func TestSessionEndInAPaneTaggedBefore16EndsItsAgent(t *testing.T) {
	f := newFixture(t)
	f.startAgent(at(0), "startup")
	f.mu.Lock()
	p := f.panes["%1"]
	p.WsPane, p.WsSession = featPane.DisplayID(), featID.DisplayID()
	f.panes["%1"] = p
	f.mu.Unlock()
	f.hook("%1", "SessionEnd", at(1), nil)
	if id, open, err := agent.Current(f.st, featPane); err != nil || open {
		t.Errorf("after quitting, the pane's agent = %s, %v, %v; want none", id, open, err)
	}
}

// When the task's goal changes, the next message reminds the agent again,
// naming the new goal.
func TestAChangedGoalRemindsTheAgentAgain(t *testing.T) {
	f := newFixture(t)
	f.startAgent(at(0), "startup")
	f.hook("%1", "UserPromptSubmit", at(1), nil)
	f.exec(`UPDATE task SET about = 'Ship the fix · then rest' WHERE id = ?`, string(featID))
	_, ctx := answerOf(t, f.hook("%1", "UserPromptSubmit", at(2), nil))
	if !strings.Contains(ctx, `your task's goal is now "Ship the fix"`) {
		t.Errorf("after the goal changed, the answer = %q, want the reminder naming it", ctx)
	}
}

// otherHarness is a valid envelope of a harness wispd doesn't apply yet,
// as wisp's own pane hooks or a newer build may spool.
func otherHarness(t *testing.T) wire.HookEnvelope {
	t.Helper()
	e, err := wire.NewEnvelope("other", "Stop", []byte(`{}`), at(0))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// A spooled envelope of another harness is its own failure: it is logged
// and counts as applied, and the envelopes after it apply.
func TestASpooledEnvelopeOfAnotherHarnessDoesntStopTheSpool(t *testing.T) {
	f := newFixture(t)
	other := otherHarness(t)
	good := f.env("%1", "UserPromptSubmit", at(1), nil)
	if err := ApplyAll(context.Background(), f.d, []wire.HookEnvelope{other, good}); err != nil {
		t.Fatalf("ApplyAll = %v, want nil", err)
	}
	if f.status("%1") != status.Working {
		t.Errorf("the envelope after another harness's didn't apply: status %q", f.status("%1"))
	}
	if ok, _ := turn.Applied(f.st.DB, other.ID); !ok {
		t.Error("the other harness's envelope isn't in the inbox")
	}
	if !strings.Contains(strings.Join(f.logs, "\n"), other.ID) {
		t.Errorf("the log doesn't name the other harness's envelope:\n%s", strings.Join(f.logs, "\n"))
	}
}

// Drained from the spool, another harness's envelope leaves new/ with the
// rest: the next pass isn't held up by it.
func TestADrainPastAnotherHarnessEmptiesTheSpool(t *testing.T) {
	f := newFixture(t)
	s, err := spool.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	good := f.env("%1", "UserPromptSubmit", at(1), nil)
	for _, e := range []wire.HookEnvelope{otherHarness(t), good} {
		if err := s.Put(e); err != nil {
			t.Fatal(err)
		}
	}
	apply := func(ctx context.Context, envs []wire.HookEnvelope) error { return ApplyAll(ctx, f.d, envs) }
	for pass := range 2 {
		if _, err := s.Drain(context.Background(), 10, apply); err != nil {
			t.Fatalf("pass %d: Drain = %v", pass, err)
		}
	}
	c, err := s.Count()
	if err != nil || c.New != 0 || c.Bad != 0 {
		t.Errorf("after two passes the spool holds %+v (%v), want nothing", c, err)
	}
	if f.status("%1") != status.Working {
		t.Errorf("the good envelope didn't apply: status %q", f.status("%1"))
	}
}

// A late SessionStart, replayed after a newer one of the same agent, keeps
// the agent's resume command and its current conversation: the newer
// start's.
func TestALateSessionStartKeepsTheNewerResumeRecord(t *testing.T) {
	f := newFixture(t)
	start := func(when time.Time, session string) wire.HookEnvelope {
		e := f.env("%1", "SessionStart", when, map[string]any{"source": "clear", "session_id": session})
		e.Owner = &wire.HookOwner{PID: 4242, Args: []string{"claude"}}
		return e
	}
	f.startAgent(at(0), "startup")
	late := start(at(1), "E")
	f.post(start(at(2), "D"), Request{})
	f.replay(late)
	id := string(f.open("%1"))
	if got := f.value(`SELECT resume_command FROM agent WHERE id = ?`, id); got != `["claude","--resume","D"]` {
		t.Errorf("resume command = %s, want the newer start's", got)
	}
	latest := `SELECT session_id FROM conversation WHERE agent_id = ? ORDER BY started_at DESC, rowid DESC LIMIT 1`
	if got := f.value(latest, id); got != "D" {
		t.Errorf("the agent's current conversation = %s, want D", got)
	}
}

// You quit Claude in %1 and resume it in %2: the agent moves. A Stop from
// %1 from before the quit, replayed, starts no agent there.
func TestALateHookAfterTheAgentMovedPanesStartsNone(t *testing.T) {
	f := newFixture(t)
	id := f.startAgent(at(0), "startup")
	late := f.env("%1", "Stop", at(1), nil)
	f.hook("%1", "UserPromptSubmit", at(2), nil)
	f.hook("%1", "SessionEnd", at(3), nil)
	f.hook("%2", "SessionStart", at(4), map[string]any{"source": "resume"})
	if f.open("%2") != id {
		t.Fatalf("the resume didn't move the agent to %%2")
	}
	f.replay(late)
	if got := f.open("%1"); got != "" {
		t.Errorf("the late Stop started agent %s in %%1, which nothing will end", got)
	}
}

// As above, with nothing between the held Stop and the quit: the quit's
// own None, a hook's, still says the pane changed after the Stop, so the
// Stop starts no agent there. Only the check's None rows don't count
// (7b.20 I1).
func TestALateHookBeforeTheQuitStartsNoneAfterTheAgentMoved(t *testing.T) {
	f := newFixture(t)
	id := f.startAgent(at(0), "startup")
	f.hook("%1", "UserPromptSubmit", at(1), nil)
	late := f.env("%1", "Stop", at(2), nil)
	f.hook("%1", "SessionEnd", at(3), nil)
	f.hook("%2", "SessionStart", at(4), map[string]any{"source": "resume"})
	if f.open("%2") != id {
		t.Fatalf("the resume didn't move the agent to %%2")
	}
	f.replay(late)
	if got := f.open("%1"); got != "" {
		t.Errorf("the late Stop started agent %s in %%1, which nothing will end", got)
	}
}

// An envelope with no time is taken as of its arrival: it applies, and
// isn't dropped as one too old to tell apart.
func TestAnEnvelopeWithNoTimeAppliesAsOfItsArrival(t *testing.T) {
	f := newFixture(t)
	e := f.env("%1", "UserPromptSubmit", time.Time{}, nil)
	f.replay(e)
	if f.status("%1") != status.Working {
		t.Errorf("an envelope with no time didn't apply: status %q\n%s", f.status("%1"), strings.Join(f.logs, "\n"))
	}
	if got := f.value(`SELECT since FROM status WHERE agent_id = ?`, string(f.open("%1"))); got != sqlite.Stamp(at(60)) {
		t.Errorf("since = %s, want its arrival, %s", got, sqlite.Stamp(at(60)))
	}
}

// A hook from a clock that runs ahead is taken as of now: its status
// doesn't freeze the pane until the clock catches up.
func TestAHookFromTheFutureIsTakenAsOfNow(t *testing.T) {
	f := newFixture(t)
	f.startAgent(at(0), "startup")
	f.hook("%1", "UserPromptSubmit", at(60).Add(time.Hour), nil)
	f.hook("%1", "Stop", at(60), nil)
	if got := f.status("%1"); got != status.Done {
		t.Errorf("after a prompt from an hour ahead and a Stop now, status = %q, want done", got)
	}
}

// A turn that ends in failure ends: StopFailure records turn.ended.
func TestStopFailureRecordsTurnEnded(t *testing.T) {
	f := newFixture(t)
	id := f.startAgent(at(0), "startup")
	f.hook("%1", "UserPromptSubmit", at(1), nil)
	e, err := wire.NewEnvelope("claude", "StopFailure", []byte(`{"session_id":"C","error":"rate_limit"}`), at(2))
	if err != nil {
		t.Fatal(err)
	}
	e.Pane, e.TmuxSocket, e.WsPane = "%1", tmuxSocket, string(featPane)
	f.post(e, Request{})
	checkTurn(t, f.events(turn.Ended), id, at(2))
}

// A hook dropped because wispd can't be sure of its pane is logged, by its
// id and the reason.
func TestADroppedHookIsLogged(t *testing.T) {
	f := newFixture(t)
	other := f.env("%1", "UserPromptSubmit", at(0), nil)
	other.TmuxSocket = "/tmp/tmux-501/other"
	gone := f.env("%9", "UserPromptSubmit", at(1), nil)
	retagged := f.env("%1", "UserPromptSubmit", at(2), nil)
	retagged.WsPane = string(qidtest.ID[qid.Pane](7))
	f.replay(other, gone, retagged)
	logs := strings.Join(f.logs, "\n")
	for _, e := range []wire.HookEnvelope{other, gone, retagged} {
		if !strings.Contains(logs, e.ID) {
			t.Errorf("the log doesn't name dropped hook %s:\n%s", e.ID, logs)
		}
	}
}

// idAt is an envelope id, a UUIDv7, made at when.
func idAt(t *testing.T, when time.Time) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	ms := uint64(when.UnixMilli())
	for i := range 6 {
		b[i] = byte(ms >> (40 - 8*i))
	}
	b[6] = 0x70 | b[6]&0x0f // version 7
	b[8] = 0x80 | b[8]&0x3f // the RFC 4122 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// The events chore forgets an inbox id a week after it applied
// (turn.InboxKeep). A copy of that envelope replayed later must still
// apply nothing: it is dropped as too old, never applied again. That holds
// for an envelope with no time, aged by its id's, and for one from a clock
// ahead, whose id the inbox keeps until its time is a week old.
func TestAReplayAfterTheInboxForgetsItsIdAppliesNothing(t *testing.T) {
	applied := at(60)
	for _, c := range []struct {
		name   string
		set    func(t *testing.T, e *wire.HookEnvelope)
		replay time.Time
	}{
		{"its own time", func(*testing.T, *wire.HookEnvelope) {}, applied.Add(turn.InboxKeep + time.Second)},
		{"no time", func(t *testing.T, e *wire.HookEnvelope) { e.At, e.ID = time.Time{}, idAt(t, at(1)) }, applied.Add(turn.InboxKeep + time.Second)},
		{"a clock an hour ahead", func(_ *testing.T, e *wire.HookEnvelope) { e.At = applied.Add(time.Hour) }, applied.Add(turn.InboxKeep + 30*time.Minute)},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.startAgent(at(0), "startup")
			e := f.env("%1", "UserPromptSubmit", at(1), nil)
			c.set(t, &e)
			f.post(e, Request{})
			if n := len(f.events(turn.Started)); n != 1 {
				t.Fatalf("turn.started events = %d, want 1", n)
			}

			f.d.Now = func() time.Time { return c.replay }
			if _, err := turn.Forget(f.st.DB, c.replay.Add(-turn.InboxKeep)); err != nil {
				t.Fatal(err)
			}
			f.replay(e)
			if n := len(f.events(turn.Started)); n != 1 {
				t.Errorf("turn.started events = %d after the replay, want still 1: it applied again", n)
			}
		})
	}
}

// A posted hook of any harness whose apply fails is answered with the
// error, which the hook prints (Claude's) or logs (the router's), as the
// in-process apply did; it counts as applied. A spooled one's is logged.
func TestAPostedHooksErrorIsItsAnswer(t *testing.T) {
	f := newFixture(t)
	claudeEnv := f.env("%1", "Stop", at(0), nil)
	claudeEnv.Payload = json.RawMessage(`{"session_id":7}`)
	routerEnv := f.routerEnv("%1", wire.EventRouterError, nil)
	routerEnv.Payload = json.RawMessage(`{"event":7}`)
	for _, e := range []wire.HookEnvelope{claudeEnv, routerEnv} {
		t.Run(e.Harness, func(t *testing.T) {
			ans := f.post(e, Request{})
			if ans.Error == nil || ans.Error.Message == "" {
				t.Fatalf("answer = %+v, want the apply's error", ans)
			}
			if ok, _ := turn.Applied(f.st.DB, e.ID); !ok {
				t.Error("the failed envelope isn't in the inbox: it would come back")
			}
		})
	}
}
