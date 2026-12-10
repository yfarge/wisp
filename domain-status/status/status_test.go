package status

import (
	"path/filepath"
	"testing"
	"time"

	"wisp/domain-task/task"
	"wisp/gateway/sqlite"
)

type fixture struct {
	st *sqlite.Store
	ws *task.Worktree
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &task.Worktree{Name: "feat", Repo: "github.com/acme/backend", RepoName: "backend", Path: t.TempDir()}
	if err := task.Create(st, w); err != nil {
		t.Fatal(err)
	}
	return &fixture{st: st, ws: w}
}

func (f *fixture) register(t *testing.T, id, tmuxPane, window string) {
	t.Helper()
	if err := Register(f.st, Pane{ID: id, SessionID: f.ws.TaskID, TmuxPane: tmuxPane, Window: window}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) set(t *testing.T, id string, s Status, reason string) bool {
	t.Helper()
	changed, err := Set(f.st, Change{PaneID: id, Status: s, Reason: reason, Agent: "claude", Source: SourceHook})
	if err != nil {
		t.Fatal(err)
	}
	return changed
}

func (f *fixture) events(t *testing.T, id string) []Event {
	t.Helper()
	ev, err := Events(f.st, id, 100)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestSetRecordsAnEventOnlyWhenTheStatusChanges(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")

	if !f.set(t, "p1", Working, "") {
		t.Error("first status not reported as a change")
	}
	if f.set(t, "p1", Working, "") {
		t.Error("the same status again reported as a change")
	}
	if !f.set(t, "p1", NeedsYou, ReasonApproval) {
		t.Error("working → needs you not reported as a change")
	}
	if !f.set(t, "p1", NeedsYou, ReasonQuestion) {
		t.Error("a new reason not reported as a change")
	}

	ev := f.events(t, "p1")
	if len(ev) != 3 {
		t.Fatalf("events = %d, want 3: %+v", len(ev), ev)
	}
	last := ev[0] // newest first
	if last.From != NeedsYou || last.To != NeedsYou || last.Reason != ReasonQuestion || last.Source != SourceHook {
		t.Errorf("newest event = %+v", last)
	}
}

func TestSetRegistersAnUnknownPane(t *testing.T) {
	f := newFixture(t)
	_, err := Set(f.st, Change{PaneID: "p9", SessionID: f.ws.TaskID, TmuxPane: "%9", Window: "@2", Status: Working, Source: SourceHook})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Get(f.st, "p9")
	if err != nil || p == nil {
		t.Fatalf("Get = %v, %v", p, err)
	}
	if p.Status != Working || p.Window != "@2" || p.TmuxPane != "%9" {
		t.Errorf("pane = %+v", p)
	}
}

func TestDoneIsUnseenAndSeenMakesItIdle(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	f.set(t, "p1", Done, "")

	changed, err := Seen(f.st, "p1")
	if err != nil || !changed {
		t.Fatalf("Seen = %v, %v", changed, err)
	}
	if p, _ := Get(f.st, "p1"); p.Status != Idle {
		t.Errorf("status after seen = %q, want idle", p.Status)
	}
	if ev := f.events(t, "p1"); ev[0].Source != SourceFocus {
		t.Errorf("seen event source = %q, want focus", ev[0].Source)
	}

	f.set(t, "p1", NeedsYou, ReasonApproval)
	if changed, _ := Seen(f.st, "p1"); changed {
		t.Error("looking at a pane cleared needs you; only answering should")
	}
}

// The 5-second check decides from a row it read earlier. A hook writing
// in between (you submitted a prompt) wins over the check's correction.
func TestAChangeDecidedFromAnOlderStatusDoesntApply(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	f.set(t, "p1", Working, "")
	read, _ := Get(f.st, "p1")

	f.set(t, "p1", Idle, "")    // Esc
	f.set(t, "p1", Working, "") // a new prompt, while the check decides
	changed, err := Set(f.st, Change{PaneID: "p1", Status: Done, Source: SourceCheck,
		Expect: &Expect{Status: read.Status, Since: read.StatusSince}})
	if err != nil || changed {
		t.Errorf("Set = %v, %v; want no change", changed, err)
	}
	if p, _ := Get(f.st, "p1"); p.Status != Working {
		t.Errorf("status = %q, want working", p.Status)
	}

	// Decided from the current status, it applies.
	read, _ = Get(f.st, "p1")
	if changed, _ := Set(f.st, Change{PaneID: "p1", Status: Done, Source: SourceCheck,
		Expect: &Expect{Status: read.Status, Since: read.StatusSince}}); !changed {
		t.Error("a change decided from the current status didn't apply")
	}
}

func TestClearRemovesTheStatus(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	f.set(t, "p1", Working, "")
	if _, err := Set(f.st, Change{PaneID: "p1", Status: None, Source: SourceHook}); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(f.st, "p1"); p.Status != None {
		t.Errorf("status = %q, want none", p.Status)
	}
}

func TestMostUrgentOrdersNeedsYouDoneWorkingIdle(t *testing.T) {
	cases := []struct {
		in   []Status
		want Status
	}{
		{[]Status{Idle, Working}, Working},
		{[]Status{Working, Done}, Done},
		{[]Status{Done, NeedsYou, Working}, NeedsYou},
		{[]Status{None, Idle}, Idle},
		{nil, None},
	}
	for _, c := range cases {
		if got := MostUrgent(c.in...); got != c.want {
			t.Errorf("MostUrgent(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestWindowIconIsTheMostUrgentPanesIcon(t *testing.T) {
	f := newFixture(t)
	f.register(t, "a", "%1", "@1")
	f.register(t, "b", "%2", "@1")
	f.register(t, "c", "%3", "@2")
	f.set(t, "a", Working, "")
	f.set(t, "b", NeedsYou, ReasonQuestion)
	f.set(t, "c", Idle, "")

	if got, _ := WindowIcon(f.st, "@1"); got != Icon(NeedsYou, ReasonQuestion) {
		t.Errorf("@1 icon = %q, want the question icon", got)
	}
	if got, _ := WindowIcon(f.st, "@2"); got != "" {
		t.Errorf("idle window icon = %q, want none", got)
	}
}

func TestIcons(t *testing.T) {
	for _, c := range []struct {
		s      Status
		reason string
		glyph  string
	}{
		{NeedsYou, ReasonApproval, "!"},
		{NeedsYou, ReasonQuestion, "?"},
		{NeedsYou, "failed: rate_limit", "✗"},
		{NeedsYou, ReasonSetupFailed, "✗"},
		{Done, "", "✓"},
		{Working, "", "●"},
		{Idle, "", ""},
	} {
		got := Glyph(c.s, c.reason)
		if got != c.glyph {
			t.Errorf("Glyph(%s, %q) = %q, want %q", c.s, c.reason, got, c.glyph)
		}
	}
}

func TestQueueListsNeedsYouFirstThenOldest(t *testing.T) {
	f := newFixture(t)
	other := &task.Worktree{Name: "other", Repo: "github.com/acme/frontend", RepoName: "frontend", Path: t.TempDir()}
	if err := task.Create(f.st, other); err != nil {
		t.Fatal(err)
	}
	third := &task.Worktree{Name: "third", Repo: "github.com/acme/frontend", RepoName: "frontend", Path: t.TempDir()}
	if err := task.Create(f.st, third); err != nil {
		t.Fatal(err)
	}
	if err := Register(f.st, Pane{ID: "o1", SessionID: other.TaskID, TmuxPane: "%5", Window: "@5"}); err != nil {
		t.Fatal(err)
	}
	if err := Register(f.st, Pane{ID: "t1", SessionID: third.TaskID, TmuxPane: "%6", Window: "@6"}); err != nil {
		t.Fatal(err)
	}
	f.register(t, "a", "%1", "@1")
	f.register(t, "b", "%2", "@1")

	f.set(t, "o1", Done, "")
	time.Sleep(5 * time.Millisecond)
	f.set(t, "a", NeedsYou, ReasonApproval)
	time.Sleep(5 * time.Millisecond)
	f.set(t, "b", NeedsYou, ReasonQuestion)
	f.set(t, "t1", Working, "")

	q, err := Queue(f.st)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 2 {
		t.Fatalf("queue = %+v, want 2 sessions", q)
	}
	if q[0].Session != "backend/feat" || q[0].Status != NeedsYou || q[0].Count != 2 || q[0].TmuxPane != "%1" {
		t.Errorf("first = %+v, want backend/feat needing you twice, oldest pane %%1", q[0])
	}
	if q[1].Session != "frontend/other" || q[1].Status != Done {
		t.Errorf("second = %+v, want frontend/other done", q[1])
	}
}

func TestStatusEventsAreKept90Days(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	now := time.Now()
	f.set(t, "p1", Working, "")
	if _, err := f.st.DB.Exec(`UPDATE status_events SET at = ?`, sqlite.Stamp(now.Add(-91*24*time.Hour))); err != nil {
		t.Fatal(err)
	}
	f.set(t, "p1", Done, "")
	if _, err := f.st.DB.Exec(`UPDATE status_events SET at = ? WHERE to_status = 'done'`, sqlite.Stamp(now.Add(-89*24*time.Hour))); err != nil {
		t.Fatal(err)
	}

	if err := PruneEvents(f.st, now); err != nil {
		t.Fatal(err)
	}
	if ev := f.events(t, "p1"); len(ev) != 1 || ev[0].To != Done {
		t.Errorf("events after prune = %+v, want only the one 89 days old", ev)
	}
}

// A status event names its task, so it still means something once the
// task and its panes are gone.
func TestStatusEventsNameTheirTask(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	f.set(t, "p1", Working, "")
	var name string
	if err := f.st.DB.QueryRow(`SELECT COALESCE(task, '') FROM status_events WHERE pane_id = 'p1'`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != f.ws.TaskName {
		t.Errorf("the event's task = %q, want %q", name, f.ws.TaskName)
	}
}

func TestSaveAgentKeepsWhatIsKnownAndFillsTheRest(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	at := time.Date(2026, 11, 19, 16, 10, 37, 0, time.UTC)
	if err := SaveAgent(f.st, "p1", AgentInfo{SessionID: "s1", TranscriptPath: "/t.jsonl", Title: "Fix it", Recap: "Recap.", RecapAt: at}); err != nil {
		t.Fatal(err)
	}
	// A later report without a title or recap keeps the old ones.
	if err := SaveAgent(f.st, "p1", AgentInfo{SessionID: "s1", LastPrompt: "why?", LastReply: "because"}); err != nil {
		t.Fatal(err)
	}
	got, err := GetAgent(f.st, "p1")
	if err != nil {
		t.Fatal(err)
	}
	want := AgentInfo{SessionID: "s1", TranscriptPath: "/t.jsonl", Title: "Fix it", Recap: "Recap.", RecapAt: at, LastPrompt: "why?", LastReply: "because"}
	if got != want {
		t.Errorf("agent = %+v\nwant    %+v", got, want)
	}
}

func TestAgentsListsLivePanesWithAStatusAndTheirDetails(t *testing.T) {
	f := newFixture(t)
	f.register(t, "a", "%1", "@1")
	f.register(t, "b", "%2", "@1")
	f.register(t, "gone", "%3", "@1")
	f.set(t, "a", Working, "")
	f.set(t, "gone", Done, "")
	if err := Detach(f.st, "gone", SourceCheck); err != nil {
		t.Fatal(err)
	}
	if err := SaveAgent(f.st, "a", AgentInfo{Title: "Fix it"}); err != nil {
		t.Fatal(err)
	}

	got, err := Agents(f.st)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "a" || got[0].Info.Title != "Fix it" || got[0].SessionID != f.ws.TaskID {
		t.Errorf("Agents = %+v", got)
	}
}

func TestSaveTranscriptReplacesTheExchangeAndRecap(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	if err := SaveAgent(f.st, "p1", AgentInfo{Title: "Fix it", Recap: "Old recap.", RecapAt: time.Now(), LastPrompt: "a", LastReply: "b"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveTranscript(f.st, "p1", AgentInfo{LastPrompt: "c", LastReply: "d"}); err != nil {
		t.Fatal(err)
	}
	got, _ := GetAgent(f.st, "p1")
	if got.Title != "Fix it" || got.Recap != "" || !got.RecapAt.IsZero() || got.LastPrompt != "c" || got.LastReply != "d" {
		t.Errorf("agent = %+v", got)
	}
}

func TestResumeRecordRoundTripAndClear(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	rec := Resume{Command: []string{"claude", "--resume", "S"}, Cwd: "/wt", OwnerPID: 42, OwnerStarted: "Mon Dec  7 09:00:00 2026"}
	if err := SetResume(f.st, "p1", rec); err != nil {
		t.Fatal(err)
	}
	if err := MarkRestore(f.st, "p1", RestoreTried); err != nil {
		t.Fatal(err)
	}
	if err := SetResume(f.st, "p1", rec); err != nil { // re-recorded: the try succeeded
		t.Fatal(err)
	}
	got, err := GetResume(f.st, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Command) != 3 || got.Cwd != "/wt" || got.OwnerPID != 42 || got.OwnerStarted != rec.OwnerStarted || got.RestoreState != "" {
		t.Errorf("resume = %+v", got)
	}
	if err := SetResumeCwd(f.st, "p1", "/wt/sub"); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetResume(f.st, "p1"); got.Cwd != "/wt/sub" {
		t.Errorf("cwd = %q", got.Cwd)
	}
	if err := ClearResume(f.st, "p1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetResume(f.st, "p1"); got.Command != nil {
		t.Errorf("after clear = %+v", got)
	}
}

func TestRecordedListsTheLivePanesWithAnOwner(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	f.register(t, "p2", "%2", "@1")
	if err := SetResume(f.st, "p1", Resume{Command: []string{"claude"}, OwnerPID: 7}); err != nil {
		t.Fatal(err)
	}
	got, err := Recorded(f.st)
	if err != nil || len(got) != 1 || got[0].PaneID != "p1" || got[0].TmuxPane != "%1" {
		t.Errorf("Recorded = %+v, %v", got, err)
	}
}

func TestMarkRestoreDropsTheDeadOwner(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	if err := SetResume(f.st, "p1", Resume{Command: []string{"claude", "--resume", "S"}, OwnerPID: 42, OwnerStarted: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := MarkRestore(f.st, "p1", RestoreTried); err != nil {
		t.Fatal(err)
	}
	got, _ := GetResume(f.st, "p1")
	if got.OwnerPID != 0 || got.OwnerStarted != "" || got.RestoreState != RestoreTried || len(got.Command) != 3 {
		t.Errorf("after MarkRestore = %+v, want the command kept, tried and no owner", got)
	}
}

func TestANewConversationForgetsWhatWasKnownOfTheOldOne(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	if err := SaveAgent(f.st, "p1", AgentInfo{SessionID: "A", Title: "Fix webhooks", Recap: "Recap.", RecapAt: time.Now(), LastPrompt: "a", LastReply: "b"}); err != nil {
		t.Fatal(err)
	}

	// SessionStart again for A (claude --resume A): nothing is lost.
	if err := NewConversation(f.st, "p1", AgentInfo{SessionID: "A", TranscriptPath: "/a.jsonl"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetAgent(f.st, "p1"); got.Title != "Fix webhooks" || got.LastPrompt != "a" {
		t.Errorf("the same conversation lost its details: %+v", got)
	}
	// /clear, /resume or a new claude: B is another conversation.
	if err := NewConversation(f.st, "p1", AgentInfo{SessionID: "B", TranscriptPath: "/b.jsonl"}); err != nil {
		t.Fatal(err)
	}
	want := AgentInfo{SessionID: "B", TranscriptPath: "/b.jsonl"}
	if got, _ := GetAgent(f.st, "p1"); got != want {
		t.Errorf("agent = %+v\nwant    %+v", got, want)
	}
}

func TestANewConversationWithNoTranscriptYetForgetsTheOldPath(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	if err := SaveAgent(f.st, "p1", AgentInfo{SessionID: "A", TranscriptPath: "/a.jsonl", Title: "Fix webhooks"}); err != nil {
		t.Fatal(err)
	}
	if err := NewConversation(f.st, "p1", AgentInfo{SessionID: "B"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetAgent(f.st, "p1"); got != (AgentInfo{SessionID: "B"}) {
		t.Errorf("agent = %+v, want only B's id", got)
	}
}
