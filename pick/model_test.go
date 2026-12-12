package pick

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-status/status"
)

type fakeActions struct {
	calls    []string
	dirty    int
	unpushed int
	checkErr error
	leaveErr error
}

func (f *fakeActions) Switch(it *view.Item, pane string) error {
	f.calls = append(f.calls, "switch "+it.Session+" "+pane)
	return nil
}
func (f *fakeActions) Start(it *view.Item) error {
	f.calls = append(f.calls, "start "+it.Name)
	return nil
}
func (f *fakeActions) Leave() error { f.calls = append(f.calls, "leave"); return f.leaveErr }
func (f *fakeActions) Remove(it *view.Item) error {
	f.calls = append(f.calls, "remove "+it.Name)
	return nil
}
func (f *fakeActions) Rerun(it *view.Item) error {
	f.calls = append(f.calls, "setup "+it.Name)
	return nil
}
func (f *fakeActions) Archive(it *view.Item) error {
	f.calls = append(f.calls, "archive "+it.Name)
	return nil
}
func (f *fakeActions) Unsaved(*view.Item) (int, int, error) { return f.dirty, f.unpushed, f.checkErr }
func (f *fakeActions) Create(from *view.Item, name string) error {
	f.calls = append(f.calls, "create "+name+" from "+from.Name)
	return nil
}

var now = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// item is a task with one repo, as Assemble makes it. A name repo/branch
// names its repo and branch.
func item(name string, live bool, agents ...view.AgentRow) view.Item {
	repo, branch, _ := strings.Cut(name, "/")
	it := view.Item{Name: name, Session: name, Live: live, Agents: agents,
		Repos: []view.RepoRow{{Repo: repo, Name: branch, Branch: branch, Created: now.Add(-48 * time.Hour)}}}
	settle(&it)
	return it
}

// settle sets what Assemble derives from the rest of an Item, by the
// owners' rules: a stopped task has no agents; agents come most urgent
// first; then its attention, urgency, since and line.
func settle(it *view.Item) {
	if !it.Live {
		it.Agents = nil
	}
	sort.SliceStable(it.Agents, func(i, j int) bool {
		a, b := it.Agents[i], it.Agents[j]
		return status.Before(status.Status(a.Status), a.Since, status.Status(b.Status), b.Since)
	})
	it.Attention = ""
	if it.Live && !it.Archived {
		it.Attention = string(status.Idle)
		if len(it.Agents) > 0 {
			it.Attention = it.Agents[0].Status
		}
	}
	it.Urgency = status.Rank(status.Status(it.Attention))
	it.Since = time.Time{}
	for _, r := range it.Repos {
		if r.Created.After(it.Since) {
			it.Since = r.Created
		}
	}
	if len(it.Agents) > 0 && !it.Agents[0].Since.IsZero() {
		it.Since = it.Agents[0].Since
	}
	it.Line, it.LineIsTitle = it.Outcome, false
	if it.Line == "" && len(it.Agents) > 0 && it.Agents[0].Title != "" {
		it.Line, it.LineIsTitle = it.Agents[0].Title, true
	}
}

// sorted puts items in Assemble's order (Decision 6): archived last, then
// by attention and since as status.Before orders them, then by name.
func sorted(items []view.Item) []view.Item {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Archived != b.Archived {
			return !a.Archived
		}
		if a.Urgency != b.Urgency || !a.Since.Equal(b.Since) {
			return status.Before(status.Status(a.Attention), a.Since, status.Status(b.Attention), b.Since)
		}
		return a.Name < b.Name
	})
	return items
}

// named is the item called name in items.
func named(t *testing.T, items []view.Item, name string) *view.Item {
	t.Helper()
	for i := range items {
		if items[i].Name == name {
			return &items[i]
		}
	}
	t.Fatalf("no item %s", name)
	return nil
}

func agent(window string, s status.Status, ago time.Duration) view.AgentRow {
	return view.AgentRow{Pane: "p-" + window, TmuxPane: "%" + window, Window: window, Status: string(s), Since: now.Add(-ago), Title: "title " + window}
}

func sample() []view.Item {
	return sorted([]view.Item{
		item("backend/idle-one", true, agent("1", status.Idle, 3*time.Hour)),
		item("backend/waiting", true, agent("2", status.NeedsYou, 10*time.Minute), agent("3", status.Working, time.Minute)),
		item("frontend/busy", true, agent("4", status.Working, 2*time.Minute)),
		item("frontend/old-wait", true, agent("5", status.NeedsYou, time.Hour)),
		item("backend/no-session", false),
		item("data/finished", true, agent("6", status.Done, 5*time.Minute)),
	})
}

func newModel(t *testing.T, items []view.Item) (*Model, *fakeActions) {
	t.Helper()
	acts := &fakeActions{}
	m := New(Options{Actions: acts, Now: func() time.Time { return now }})
	m.SetItems(items)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return m, acts
}

func key(k string) tea.KeyMsg {
	switch k {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case "f12":
		return tea.KeyMsg{Type: tea.KeyF12}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

// press sends keys, running any command they return as tea would.
func press(m *Model, keys ...string) {
	for _, k := range keys {
		_, cmd := m.Update(key(k))
		for cmd != nil {
			msg := cmd()
			if msg == nil {
				break
			}
			if _, ok := msg.(tea.QuitMsg); ok {
				break
			}
			_, cmd = m.Update(msg)
		}
	}
}

func typed(m *Model, s string) {
	for _, r := range s {
		press(m, string(r))
	}
}

func listText(m *Model) []string {
	var out []string
	for _, line := range strings.Split(ansi.Strip(m.View()), "\n") {
		left := line
		if i := strings.Index(line, "│"); i >= 0 {
			left = line[:i]
		}
		out = append(out, strings.TrimRight(left, " "))
	}
	return out
}

func TestSectionsInOrderWithCountsAndHiddenOnesCollapsed(t *testing.T) {
	m, _ := newModel(t, sample())
	text := strings.Join(listText(m), "\n")
	order := []string{"NEEDS YOU · 2", "frontend/old-wait", "backend/waiting", "DONE · 1", "data/finished",
		"WORKING · 1", "frontend/busy", "IDLE · 1", "backend/idle-one", "1 more (. to show)"}
	pos := 0
	for _, want := range order {
		i := strings.Index(text[pos:], want)
		if i < 0 {
			t.Fatalf("%q missing or out of order in\n%s", want, text)
		}
		pos += i + len(want)
	}
	if strings.Contains(text, "backend/no-session") {
		t.Error("a worktree with no session shows before . is pressed")
	}
	press(m, ".")
	if !strings.Contains(strings.Join(listText(m), "\n"), "backend/no-session") {
		t.Error(". didn't show the worktree with no session")
	}
}

func TestAgesAlignInOneColumn(t *testing.T) {
	m, _ := newModel(t, sample())
	end := -1
	for _, line := range listText(m) {
		for _, age := range []string{"10m", "1h", "5m", "2m", "3h"} {
			if strings.HasSuffix(line, " "+age) {
				if end >= 0 && len([]rune(line)) != end {
					t.Errorf("age column out of line: %q ends at %d, others at %d", line, len([]rune(line)), end)
				}
				end = len([]rune(line))
			}
		}
	}
	if end < 0 {
		t.Fatal("no ages found")
	}
}

func TestCursorFollowsTheWorktreeWhenRowsReorder(t *testing.T) {
	m, _ := newModel(t, sample())
	press(m, "j", "j") // old-wait → waiting → finished
	if got := m.Selected().Name; got != "data/finished" {
		t.Fatalf("selected %q", got)
	}
	items := sample()
	finished := named(t, items, "data/finished")
	finished.Agents[0].Status = string(status.Working)
	settle(finished)
	m.SetItems(sorted(items))
	if got := m.Selected().Name; got != "data/finished" {
		t.Errorf("after a reorder the cursor is on %q, want data/finished", got)
	}
}

func TestNextWaitingGoesToTheLongestWait(t *testing.T) {
	m, _ := newModel(t, sample())
	press(m, "j", "j", "j", "n")
	if got := m.Selected().Name; got != "frontend/old-wait" {
		t.Errorf("n went to %q, want frontend/old-wait", got)
	}
}

// n goes to what needs you, the longest waiting first, then to what's
// done, the longest done first: by urgency, then the oldest since. Once
// you've dealt with one (here, it's working again), n goes to the next.
func TestNextWaitingTakesTheLongestWaiting(t *testing.T) {
	items := sorted([]view.Item{
		item("newer-wait", true, agent("1", status.NeedsYou, 10*time.Minute)),
		item("older-wait", true, agent("2", status.NeedsYou, time.Hour)),
		item("newer-done", true, agent("3", status.Done, 5*time.Minute)),
		item("older-done", true, agent("4", status.Done, 2*time.Hour)),
		item("busy", true, agent("5", status.Working, 3*time.Hour)),
	})
	m, _ := newModel(t, items)
	press(m, "G")
	for _, want := range []string{"older-wait", "newer-wait", "older-done", "newer-done"} {
		press(m, "n")
		if got := m.Selected().Name; got != want {
			t.Fatalf("n went to %q, want %q", got, want)
		}
		dealt := named(t, items, want)
		dealt.Agents[0].Status = string(status.Working)
		settle(dealt)
		m.SetItems(sorted(items))
	}
	press(m, "n")
	if !strings.Contains(bottomLine(m), "nothing is waiting on you") {
		t.Errorf("with nothing waiting, n says %q", bottomLine(m))
	}
}

func TestEnterSwitchesToTheSessionAndInTheAgentsToThePane(t *testing.T) {
	m, acts := newModel(t, sample())
	press(m, "j", "enter") // backend/waiting
	press(m, "right", "j", "enter")
	want := []string{"switch backend/waiting ", "switch backend/waiting %3"}
	if strings.Join(acts.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %q, want %q", acts.calls, want)
	}
}

func TestRightMovesIntoTheAgentsOnlyWhenThereAreSome(t *testing.T) {
	m, _ := newModel(t, sample())
	press(m, ".")
	for m.Selected().Name != "backend/no-session" {
		press(m, "j")
	}
	press(m, "right")
	if m.InAgents() {
		t.Error("moved into the agents of a worktree with none")
	}
}

func TestFilterTheListThenEscClearsItBeforeLeaving(t *testing.T) {
	m, acts := newModel(t, sample())
	press(m, "/")
	typed(m, "busy")
	press(m, "enter")
	lines := strings.Join(listText(m), "\n")
	if !strings.Contains(lines, "/ busy") || !strings.Contains(lines, "frontend/busy") || strings.Contains(lines, "backend/waiting") {
		t.Errorf("filtered list:\n%s", lines)
	}
	press(m, "esc")
	if strings.Contains(strings.Join(listText(m), "\n"), "/ busy") || len(acts.calls) != 0 {
		t.Errorf("first esc didn't just clear the filter: calls %q", acts.calls)
	}
	press(m, "esc")
	if len(acts.calls) != 1 || acts.calls[0] != "leave" {
		t.Errorf("second esc: calls %q, want leave", acts.calls)
	}
}

func TestFilterMatchesAgentTitles(t *testing.T) {
	m, _ := newModel(t, sample())
	press(m, "/")
	typed(m, "title 6")
	if got := m.Selected().Name; got != "data/finished" {
		t.Errorf("filtering by an agent's title selected %q", got)
	}
}

func TestAgentFilterAndEscBack(t *testing.T) {
	m, _ := newModel(t, sample())
	press(m, "j", "right", "/")
	typed(m, "title 3")
	press(m, "enter")
	if got := m.SelectedAgent(); got == nil || got.Window != "3" {
		t.Fatalf("agent filter selected %+v", got)
	}
	press(m, "esc")
	if !m.InAgents() {
		t.Error("esc with an agent filter left the agents instead of clearing it")
	}
	press(m, "esc")
	if m.InAgents() {
		t.Error("second esc didn't go back to the list")
	}
}

func bottomLine(m *Model) string {
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	return lines[len(lines)-1]
}

func TestBottomLineShowsTheKeysForWhereTheFocusIs(t *testing.T) {
	items := sample()
	named(t, items, "frontend/old-wait").Repos[0].Setup = view.SetupRow{State: "succeeded", Stale: true, Rerun: true}
	m, _ := newModel(t, items)
	line := bottomLine(m)
	for _, want := range []string{"enter switch", "s rerun setup", "→ agents", "n next waiting", "/ filter", "? keys", "esc back"} {
		if !strings.Contains(line, want) {
			t.Errorf("list line %q lacks %q", line, want)
		}
	}
	press(m, "j")
	if strings.Contains(bottomLine(m), "rerun setup") {
		t.Error("s rerun setup shows for a worktree whose setup is fine")
	}
	press(m, "right")
	line = bottomLine(m)
	if !strings.Contains(line, "enter switch to agent") || !strings.Contains(line, "← back") {
		t.Errorf("agents line = %q", line)
	}
	press(m, "left", ".")
	for m.Selected().Name != "backend/no-session" {
		press(m, "j")
	}
	if line := bottomLine(m); !strings.Contains(line, "enter start") || strings.Contains(line, "→ agents") {
		t.Errorf("no-session line = %q", line)
	}
}

func TestBottomLineDropsHintsWhenNarrowButKeepsHelpAndBack(t *testing.T) {
	m, _ := newModel(t, sample())
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	line := bottomLine(m)
	if !strings.Contains(line, "? keys") || !strings.Contains(line, "esc back") || strings.Contains(line, "n next waiting") {
		t.Errorf("narrow line = %q", line)
	}
	if ansi.StringWidth(line) > 40 {
		t.Errorf("line is %d wide", ansi.StringWidth(line))
	}
}

func TestRemoveRefusesToLoseWork(t *testing.T) {
	m, acts := newModel(t, sample())
	acts.dirty = 2
	press(m, "x")
	if !strings.Contains(bottomLine(m), "2 uncommitted") || strings.Contains(strings.Join(acts.calls, ""), "remove") {
		t.Errorf("line = %q, calls %q", bottomLine(m), acts.calls)
	}
}

func TestRemoveRefusesWhenGitCantSayWhatWouldBeLost(t *testing.T) {
	m, acts := newModel(t, sample())
	acts.checkErr = errors.New("index file corrupt")
	press(m, "x")
	if !strings.Contains(bottomLine(m), "couldn't check") || strings.Contains(bottomLine(m), "?") {
		t.Errorf("line = %q, want a refusal, not a question", bottomLine(m))
	}
}

func TestRemoveAsksFirst(t *testing.T) {
	m, acts := newModel(t, sample())
	press(m, "x")
	if !strings.Contains(bottomLine(m), "remove frontend/old-wait?") {
		t.Fatalf("line = %q", bottomLine(m))
	}
	press(m, "n")
	if len(acts.calls) != 0 {
		t.Errorf("n removed it: %q", acts.calls)
	}
	press(m, "x", "y")
	if len(acts.calls) != 1 || acts.calls[0] != "remove frontend/old-wait" {
		t.Errorf("calls = %q", acts.calls)
	}
}

func TestCreateAsksForANameInTheSelectedRepo(t *testing.T) {
	m, acts := newModel(t, sample())
	press(m, "c")
	if !strings.Contains(bottomLine(m), "new task in frontend") {
		t.Fatalf("line = %q", bottomLine(m))
	}
	typed(m, "ENG-1")
	press(m, "enter")
	if len(acts.calls) != 1 || acts.calls[0] != "create ENG-1 from frontend/old-wait" {
		t.Errorf("calls = %q", acts.calls)
	}
}

func TestDetailShowsTheAgentsWithRecapOrLastExchange(t *testing.T) {
	items := sample()
	w := items[1] // backend/waiting
	w.Agents[0].Recap, w.Agents[0].RecapAt = "Moved the webhooks.", now.Add(-time.Minute)
	w.Agents[1].LastPrompt, w.Agents[1].LastReply = "why?", "because."
	w.Agents[0].Reason = status.ReasonApproval
	m, _ := newModel(t, items)
	press(m, "j")
	view := ansi.Strip(m.View())
	for _, want := range []string{"backend/waiting", "title 2", "→ approval", "Moved the webhooks.", "title 3", "you: why?", "because."} {
		if !strings.Contains(view, want) {
			t.Errorf("detail lacks %q:\n%s", want, view)
		}
	}
}

func TestRemoveAllowsUnpushedCommitsSinceTheBranchStays(t *testing.T) {
	m, acts := newModel(t, sample())
	acts.unpushed = 3
	press(m, "x")
	line := bottomLine(m)
	if !strings.Contains(line, "remove frontend/old-wait?") || !strings.Contains(line, "branch stays") {
		t.Errorf("line = %q", line)
	}
}

func TestArchivePutsTheSelectedWorktreeAway(t *testing.T) {
	m, acts := newModel(t, sample())
	press(m, "a")
	if len(acts.calls) != 1 || acts.calls[0] != "archive frontend/old-wait" {
		t.Errorf("calls = %q", acts.calls)
	}
	if !strings.Contains(bottomLine(m), "archived frontend/old-wait") {
		t.Errorf("line = %q", bottomLine(m))
	}
}

// paste sends text the way a terminal pastes it: one key event holding all
// of it, marked as a paste (bracketed paste), or not (a burst of input).
func paste(m *Model, s string, bracketed bool) {
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s), Paste: bracketed})
}

func TestPastingIntoTheFilters(t *testing.T) {
	for _, bracketed := range []bool{true, false} {
		m, _ := newModel(t, sample())
		press(m, "/")
		paste(m, "busy\n", bracketed)
		press(m, "enter")
		if lines := strings.Join(listText(m), "\n"); !strings.Contains(lines, "/ busy") || strings.Contains(lines, "backend/waiting") {
			t.Errorf("bracketed %v: pasting into the list filter:\n%s", bracketed, lines)
		}

		m, _ = newModel(t, sample())
		press(m, "j", "right", "/")
		paste(m, "title 3", bracketed)
		press(m, "enter")
		if got := m.SelectedAgent(); got == nil || got.Window != "3" {
			t.Errorf("bracketed %v: pasting into the agent filter selected %+v", bracketed, got)
		}
	}
}

func TestPastingANewWorktreeName(t *testing.T) {
	m, acts := newModel(t, sample())
	press(m, "c")
	paste(m, "ENG-123", true)
	press(m, "enter")
	if len(acts.calls) != 1 || !strings.Contains(acts.calls[0], "ENG-123") {
		t.Errorf("calls = %q", acts.calls)
	}
}

func TestAPasteOutsideAFilterIsNoShortcut(t *testing.T) {
	m, acts := newModel(t, sample())
	paste(m, "x", true) // x removes, when typed
	if len(acts.calls) != 0 || strings.Contains(bottomLine(m), "remove") {
		t.Errorf("a pasted x acted as a key: calls %q, line %q", acts.calls, bottomLine(m))
	}
}

// The toast is one line: a second one would push the list's top row off
// the screen.
func TestAToastWithSeveralErrorsStaysOnOneLine(t *testing.T) {
	m, _ := newModel(t, nil)
	m.say("setup backend: failed\nsetup frontend: failed")
	if strings.Contains(m.toast, "\n") {
		t.Errorf("toast %q spans two lines", m.toast)
	}
}

// detailLines is the right-hand pane of the view, one string per line.
func detailLines(m *Model) []string {
	var out []string
	for _, line := range strings.Split(ansi.Strip(m.View()), "\n") {
		if _, right, ok := strings.Cut(line, "│"); ok {
			out = append(out, strings.TrimSpace(right))
		}
	}
	return out
}

func lineWith(lines []string, prefix string) string {
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}

// A task's repos each have their own setup: one failing doesn't mark the
// others.
func TestEachRepoOfATaskShowsItsOwnSetup(t *testing.T) {
	tk := item("ENG-1", true)
	tk.Repos = []view.RepoRow{
		{Repo: "backend", Branch: "ENG-1", Setup: view.SetupRow{State: "failed", Failed: true, Rerun: true}},
		{Repo: "frontend", Branch: "ENG-1", Setup: view.SetupRow{State: "succeeded"}},
		{Repo: "data", Branch: "ENG-1", Setup: view.SetupRow{State: "running", Running: true}},
	}
	m, _ := newModel(t, []view.Item{tk})
	lines := detailLines(m)
	if l := lineWith(lines, "backend"); !strings.Contains(l, "setup failed") {
		t.Errorf("backend line %q lacks its failed setup", l)
	}
	if l := lineWith(lines, "frontend"); strings.Contains(l, "setup") {
		t.Errorf("frontend line %q shows a setup badge, but its setup is fine", l)
	}
	if l := lineWith(lines, "data"); !strings.Contains(l, "setup running") {
		t.Errorf("data line %q doesn't say its setup is running", l)
	}
	if !strings.Contains(bottomLine(m), "s rerun setup") {
		t.Errorf("bottom line %q doesn't offer s for the failed repo", bottomLine(m))
	}
}

// Enter on a worktree with no session starts it, saying so meanwhile,
// then switches; but if you've moved on before it started, it stays put.
func TestEnterStartsASessionThenSwitchesUnlessYouMovedOn(t *testing.T) {
	newServing := func() (*Model, *fakeActions) {
		acts := &fakeActions{}
		m := New(Options{Serve: true, Actions: acts, Now: func() time.Time { return now }})
		m.SetItems([]view.Item{item("backend/live", true), item("backend/stopped", false)})
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
		press(m, ".", "j") // backend/stopped
		return m, acts
	}

	m, acts := newServing()
	press(m, "enter")
	if want := "start backend/stopped|switch backend/stopped "; strings.Join(acts.calls, "|") != want {
		t.Errorf("calls = %q, want %q", acts.calls, want)
	}

	m, acts = newServing()
	_, start := m.Update(key("enter")) // resume takes a while
	if !strings.Contains(bottomLine(m), "starting backend/stopped") {
		t.Errorf("line = %q while it starts", bottomLine(m))
	}
	press(m, "esc") // meanwhile, back where you were
	_, then := m.Update(start())
	if then != nil {
		if msg := then(); msg != nil {
			m.Update(msg)
		}
	}
	if want := "leave|start backend/stopped"; strings.Join(acts.calls, "|") != want {
		t.Errorf("calls = %q, want %q: no switch once you've left", acts.calls, want)
	}
}

func TestEscSaysWhenThereIsNowhereToGoBack(t *testing.T) {
	acts := &fakeActions{leaveErr: errors.New("no other session to go back to")}
	m := New(Options{Serve: true, Actions: acts, Now: func() time.Time { return now }})
	m.SetItems(sample())
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	press(m, "esc")
	if !strings.Contains(bottomLine(m), "no other session") {
		t.Errorf("line = %q", bottomLine(m))
	}
}

// A worktree whose worktree is gone can't be started: the picker says
// it's gone instead of offering Enter, which resume would refuse.
func TestAWorktreeWhoseWorktreeIsGoneIsntOfferedToStart(t *testing.T) {
	gone := item("backend/gone", false)
	gone.Archived, gone.Gone, gone.Repos[0].Gone = true, true, true
	settle(&gone)
	m, acts := newModel(t, []view.Item{gone})
	press(m, ".")
	if l := lineWith(detailLines(m), "backend "); !strings.Contains(l, "worktree gone") {
		t.Errorf("repo line %q doesn't say the worktree is gone", l)
	}
	if view := ansi.Strip(m.View()); strings.Contains(view, "Enter resumes it") {
		t.Errorf("detail offers Enter for a gone worktree:\n%s", view)
	}
	if line := bottomLine(m); strings.Contains(line, "enter resume") {
		t.Errorf("bottom line %q offers Enter", line)
	}
	press(m, "enter")
	if len(acts.calls) != 0 || !strings.Contains(bottomLine(m), "x removes it") {
		t.Errorf("enter: calls %q, line %q", acts.calls, bottomLine(m))
	}
}

// Keys typed fast while the picker is busy arrive together, like an
// unbracketed paste. j and k so arriving still move; anything else in
// the burst makes it text, so a paste never fires a shortcut.
func TestFastMovesArentDroppedAsAPaste(t *testing.T) {
	m, acts := newModel(t, sample())
	first := m.Selected().Name
	paste(m, "jj", false)
	press(m, "k", "k")
	if got := m.Selected().Name; got != first {
		t.Errorf("after jj then k k: %s selected, want %s again", got, first)
	}
	paste(m, "jj", false)
	moved := m.Selected().Name
	if moved == first {
		t.Error("a burst of jj didn't move")
	}
	paste(m, "jj", true) // pasted, bracketed: text
	paste(m, "jx", false)
	if m.Selected().Name != moved || len(acts.calls) != 0 || strings.Contains(bottomLine(m), "remove") {
		t.Errorf("a paste acted: selected %s (want %s), calls %q, line %q", m.Selected().Name, moved, acts.calls, bottomLine(m))
	}
}

// Commits on a detached HEAD go with the worktree: no branch keeps them, so
// x refuses and says why, rather than "the branch stays".
func TestRemoveRefusesCommitsNoBranchKeeps(t *testing.T) {
	m, acts := newModel(t, sample())
	acts.checkErr = Refusal("has 2 commits on a detached HEAD, which no branch keeps")
	press(m, "x")
	line := bottomLine(m)
	if !strings.Contains(line, "frontend/old-wait has 2 commits on a detached HEAD") || strings.Contains(line, "couldn't check") || strings.Contains(line, "?") {
		t.Errorf("line = %q, want the refusal and why", line)
	}
}

// A newer wisp replaces the picker's process, which would cut off a wisp
// remove (or resume) it's running: the restart waits for it.
func TestARestartWaitsForActionsInFlight(t *testing.T) {
	acts := &fakeActions{}
	m := New(Options{Serve: true, Actions: acts, Now: func() time.Time { return now },
		Load: func() ([]view.Item, error) { return sample(), nil }, Restart: func() bool { return true }})
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	quits := func(cmd tea.Cmd) bool {
		if cmd == nil {
			return false
		}
		_, ok := cmd().(tea.QuitMsg)
		return ok
	}

	_, archive := m.Update(key("a")) // in flight until its command returns
	if _, cmd := m.Update(reloadMsg{}); quits(cmd) || m.Restart() {
		t.Error("restarted with an archive in flight")
	}
	m.Update(archive())
	if _, cmd := m.Update(reloadMsg{}); !quits(cmd) || !m.Restart() {
		t.Error("didn't restart once the archive finished")
	}
}

// With no session, setup would run hidden inside the picker: s says to
// start the worktree, whose session runs setup in its window.
func TestRerunSetupNeedsARunningSession(t *testing.T) {
	it := item("backend/no-session", false)
	it.Repos[0].Setup = view.SetupRow{State: "failed", Failed: true, Rerun: true}
	m, acts := newModel(t, []view.Item{it})
	press(m, ".")
	if strings.Contains(bottomLine(m), "s rerun setup") {
		t.Errorf("bottom line %q offers s with no session", bottomLine(m))
	}
	press(m, "s")
	if len(acts.calls) != 0 {
		t.Errorf("s ran %q with no session", acts.calls)
	}
	if !strings.Contains(bottomLine(m), "enter starts it") {
		t.Errorf("bottom line %q doesn't say how to rerun setup", bottomLine(m))
	}
}

// The key line offers s only when a repo's setup wants rerunning
// (Decision 13): not for one that went stale while its setup runs, which
// s wouldn't rerun.
func TestRerunSetupIsOfferedOnlyWhenARepoWantsIt(t *testing.T) {
	it := item("backend/feat", true, agent("1", status.Working, time.Minute))
	it.Repos[0].Setup = view.SetupRow{State: "running", Running: true, Stale: true}
	m, _ := newModel(t, []view.Item{it})
	if strings.Contains(bottomLine(m), "s rerun setup") {
		t.Errorf("bottom line %q offers s while setup runs", bottomLine(m))
	}
	if l := lineWith(detailLines(m), "backend "); !strings.Contains(l, "setup running") {
		t.Errorf("repo line %q doesn't say setup is running", l)
	}

	it.Repos[0].Setup = view.SetupRow{State: "succeeded", Stale: true, Rerun: true}
	m, _ = newModel(t, []view.Item{it})
	if !strings.Contains(bottomLine(m), "s rerun setup") {
		t.Errorf("bottom line %q doesn't offer s for stale setup", bottomLine(m))
	}
}

// prefix + s (F12 to a serving picker) selects the worktree you opened
// the picker from; from a session that isn't one, the first row.
func TestOpeningThePickerSelectsWhereYouCameFrom(t *testing.T) {
	from := "backend/waiting"
	m := New(Options{Serve: true, Actions: &fakeActions{}, Now: func() time.Time { return now },
		Load: func() ([]view.Item, error) { return sample(), nil },
		From: func() string { return from }})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	press(m, "f12")
	if got := m.Selected(); got == nil || got.Session != from {
		t.Fatalf("selected %v, want %s", got, from)
	}

	from = "keep" // not a worktree's session
	press(m, "j", "f12")
	var first string
	for _, r := range m.rows() {
		if r.it != nil {
			first = r.it.Session
			break
		}
	}
	if got := m.Selected(); got == nil || got.Session != first {
		t.Errorf("selected %v, want the first row, %s", got, first)
	}
}

// nestedItem makes a live item for the nesting tests: id is its task id, key its
// name, parent its parent's id.
func nestedItem(id, parent string, agents ...view.AgentRow) view.Item {
	it := item(id, true, agents...)
	it.ID, it.ParentID = id, parent
	return it
}

type rowKey struct {
	key   string
	depth int
}

func rowKeys(m *Model) []rowKey {
	var out []rowKey
	for _, r := range m.rows() {
		if r.it != nil {
			out = append(out, rowKey{r.it.Name, r.depth})
		}
	}
	return out
}

func nestItems() []view.Item {
	items := []view.Item{
		nestedItem("P", ""),
		nestedItem("C", "P", agent("c", status.NeedsYou, 2*time.Hour)),
		nestedItem("D", "C", agent("d", status.Working, time.Minute)),
		nestedItem("E", "P", agent("e", status.Done, time.Minute)),
		nestedItem("U", "", agent("u", status.NeedsYou, 3*time.Hour)),
	}
	items = sorted(items)
	return items
}

func TestRowsNestSubTasksUnderTheirLiveParent(t *testing.T) {
	m, _ := newModel(t, nestItems())
	rows := m.rows()
	if rows[0].header != "NEEDS YOU · 5" {
		t.Errorf("header = %q, want NEEDS YOU · 5", rows[0].header)
	}
	want := []rowKey{{"U", 0}, {"P", 0}, {"C", 1}, {"D", 2}, {"E", 1}}
	if got := rowKeys(m); !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %v, want %v", got, want)
	}
}

func sectionOf(m *Model, key string) string {
	section := ""
	for _, r := range m.rows() {
		if r.header != "" {
			section = r.header
		}
		if r.it != nil && r.it.Name == key {
			return section
		}
	}
	return ""
}

// A family sits under its most urgent member's section, which nest reads
// from the members' urgency: here a sub task that needs you, with no
// agents to say so, takes its idle parent under NEEDS YOU.
func TestFamilySectionIsItsMostUrgentMember(t *testing.T) {
	p := nestedItem("P", "")
	c := nestedItem("C", "P")
	c.Attention, c.Urgency = string(status.NeedsYou), status.Rank(status.NeedsYou)
	m, _ := newModel(t, []view.Item{c, p})
	if got, want := rowKeys(m), []rowKey{{"P", 0}, {"C", 1}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	for _, name := range []string{"P", "C"} {
		if s := sectionOf(m, name); s != "NEEDS YOU · 2" {
			t.Errorf("%s is under %q, want NEEDS YOU · 2", name, s)
		}
	}
}

func TestASubTaskOfAStoppedParentStandsAlone(t *testing.T) {
	items := nestItems()
	p := named(t, items, "P")
	p.Live = false
	settle(p)
	items = sorted(items)
	m, _ := newModel(t, items)
	if got := rowKeys(m); !slices.Contains(got, rowKey{"C", 0}) {
		t.Errorf("C should stand alone at depth 0: %v", got)
	}
	if s := sectionOf(m, "C"); !strings.HasPrefix(s, "NEEDS YOU") {
		t.Errorf("C is under %q, want NEEDS YOU", s)
	}
	press(m, ".")
	if s := sectionOf(m, "P"); !strings.HasPrefix(s, "NO SESSION") {
		t.Errorf("P is under %q, want NO SESSION", s)
	}
}

func TestAnArchivedSubTaskStandsAlone(t *testing.T) {
	items := nestItems()
	e := named(t, items, "E")
	e.Archived = true
	settle(e)
	items = sorted(items)
	m, _ := newModel(t, items)
	press(m, ".")
	if got := rowKeys(m); !slices.Contains(got, rowKey{"E", 0}) {
		t.Errorf("E should stand alone at depth 0: %v", got)
	}
	if s := sectionOf(m, "E"); !strings.HasPrefix(s, "ARCHIVED") {
		t.Errorf("E is under %q, want ARCHIVED", s)
	}
}

func TestASubTaskWhoseParentIsFilteredOutStandsAlone(t *testing.T) {
	m, _ := newModel(t, nestItems())
	m.filter = "C"
	if got, want := rowKeys(m), []rowKey{{"C", 0}}; !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %v, want %v", got, want)
	}
}

func TestNestSurvivesACycle(t *testing.T) {
	a, b := nestedItem("A", "B", agent("a", status.Working, time.Minute)), nestedItem("B", "A", agent("b", status.Working, time.Hour))
	items := []view.Item{a, b}
	items = sorted(items)
	got := nest([]*view.Item{&items[0], &items[1]})
	if len(got) != 2 || got[0].it == got[1].it {
		t.Errorf("nest = %v, want each of A and B once", got)
	}
}

// rowsText is the list's rows as the old, unnested rows() made them from
// sorted items: a header where the section changes, then each item, all at
// depth 0. It is what rows() must still give when no task has a parent.
func rowsText(rows []row) []string {
	var out []string
	for _, r := range rows {
		switch {
		case r.header != "":
			out = append(out, "# "+r.header)
		case r.more > 0:
			out = append(out, fmt.Sprintf("+%d", r.more))
		default:
			out = append(out, fmt.Sprintf("%s@%d", r.it.Name, r.depth))
		}
	}
	return out
}

func unnestedRows(sorted []view.Item, showAll bool) []string {
	sectionOf := func(it view.Item) (string, string) {
		switch {
		case it.Archived:
			return "archived", "ARCHIVED"
		case it.Attention == "":
			return "none", "NO SESSION"
		}
		return it.Attention, sectionNames[status.Status(it.Attention)]
	}
	count := map[string]int{}
	hidden := 0
	for _, it := range sorted {
		section, _ := sectionOf(it)
		count[section]++
		if it.Archived || it.Attention == "" {
			hidden++
		}
	}
	var out []string
	last := "-"
	for _, it := range sorted {
		if (it.Archived || it.Attention == "") && !showAll {
			continue
		}
		section, title := sectionOf(it)
		if section != last {
			last = section
			out = append(out, fmt.Sprintf("# %s · %d", title, count[section]))
		}
		out = append(out, it.Name+"@0")
	}
	if hidden > 0 && !showAll {
		out = append(out, fmt.Sprintf("+%d", hidden))
	}
	return out
}

// With no parent links, rows() gives the items in Assemble's order, with the
// sections and counts it always did: live, no session and archived.
func TestRowsWithNoParentsKeepSortsOrder(t *testing.T) {
	items := sample()
	archived := item("data/archived", false)
	archived.Archived = true
	settle(&archived)
	items = append(items, archived)
	for i := range items {
		items[i].ID = fmt.Sprintf("task-%d", i)
	}
	items = sorted(items)
	m, _ := newModel(t, items)
	if got, want := rowsText(m.rows()), unnestedRows(items, false); !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %v\nwant %v", got, want)
	}
	press(m, ".")
	if got, want := rowsText(m.rows()), unnestedRows(items, true); !reflect.DeepEqual(got, want) {
		t.Errorf("rows with . = %v\nwant %v", got, want)
	}
}

// Parent links that loop still list each item once. A loop is placed from
// its member Assemble puts first, and the rest follow it, deeper each step. A
// task that is its own parent stands alone.
func TestRowsPlaceEachItemOfACycleOnce(t *testing.T) {
	working := func(id, parent string, ago time.Duration) view.Item {
		return nestedItem(id, parent, agent(strings.ToLower(id), status.Working, ago))
	}
	for _, c := range []struct {
		name  string
		items []view.Item
		want  []rowKey
	}{
		{"two", []view.Item{working("A", "B", time.Minute), working("B", "A", 2*time.Minute)},
			[]rowKey{{"A", 0}, {"B", 1}}},
		// A's parent is B, B's is C and C's is A, so C is A's sub task, and
		// B is C's.
		{"three", []view.Item{working("A", "B", time.Minute), working("B", "C", 2*time.Minute), working("C", "A", 3*time.Minute)},
			[]rowKey{{"A", 0}, {"C", 1}, {"B", 2}}},
		// D hangs off the loop, under A.
		{"three with a tail", []view.Item{working("A", "B", time.Minute), working("B", "C", 2*time.Minute),
			working("C", "A", 3*time.Minute), working("D", "A", 4*time.Minute)},
			[]rowKey{{"A", 0}, {"C", 1}, {"B", 2}, {"D", 1}}},
		{"its own parent", []view.Item{working("S", "S", time.Minute), working("T", "S", 2*time.Minute)},
			[]rowKey{{"S", 0}, {"T", 1}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, _ := newModel(t, sorted(c.items))
			if got := rowKeys(m); !reflect.DeepEqual(got, c.want) {
				t.Errorf("rows = %v, want %v", got, c.want)
			}
		})
	}
}

// enter and x act on a nested row's own task, not its parent's.
func TestEnterAndRemoveActOnANestedRow(t *testing.T) {
	m, acts := newModel(t, nestItems())
	press(m, "j", "j") // U, P, then C under P
	if got := m.Selected().Name; got != "C" {
		t.Fatalf("selected %q, want C: rows %v", got, rowKeys(m))
	}
	press(m, "enter")
	press(m, "x")
	if !strings.Contains(bottomLine(m), "remove C?") {
		t.Errorf("x asks %q, want remove C?", bottomLine(m))
	}
	press(m, "y")
	if want := []string{"switch C ", "remove C"}; !reflect.DeepEqual(acts.calls, want) {
		t.Errorf("calls = %q, want %q", acts.calls, want)
	}
}

// rowNames is the names of the items with a row, top to bottom.
func rowNames(m *Model) []string {
	var out []string
	for _, r := range m.rows() {
		if r.it != nil {
			out = append(out, r.it.Name)
		}
	}
	return out
}

// A task with no worktree has no row, as in wisp list (Decision 6).
func TestATaskWithNoWorktreeHasNoRow(t *testing.T) {
	bare := view.Item{Name: "bare", Session: "bare", Live: true}
	settle(&bare)
	m, _ := newModel(t, append(sample(), bare))
	m.showAll = true
	names := rowNames(m)
	if slices.Contains(names, "bare") {
		t.Errorf("rows = %v, want none for a task with no worktree", names)
	}
	if len(names) != len(sample()) {
		t.Errorf("rows = %v, want every task of sample()", names)
	}
}

// A reload that fails keeps the rows the picker has and says why.
func TestAFailingReloadKeepsTheRowsAndSaysWhy(t *testing.T) {
	var loadErr error
	m := New(Options{Actions: &fakeActions{}, Now: func() time.Time { return now },
		Load: func() ([]view.Item, error) {
			if loadErr != nil {
				return nil, loadErr
			}
			return sample(), nil
		}})
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	before := rowNames(m)
	if len(before) == 0 {
		t.Fatal("no rows after the first load")
	}

	loadErr = errors.New("reading tasks: database is locked")
	m.Update(reloadMsg{})
	if after := rowNames(m); !reflect.DeepEqual(after, before) {
		t.Errorf("rows after a failing reload = %v, want %v", after, before)
	}
	if line := bottomLine(m); !strings.Contains(line, "reload: reading tasks: database is locked") {
		t.Errorf("bottom line = %q, want the reload's error", line)
	}
}

// A task with an unfinished run shows before . is pressed, though it has
// no session or is archived: a parked remove, archive or migrate lives
// there, and the picker is where you see it. A run that is parked, busy
// or interrupted shows its row, as it does for a task with a session.
func TestATaskWithARunIsNeverHidden(t *testing.T) {
	items := sample()
	parked := item("backend/parked", false)
	parked.Run = view.RunRow{ID: "qid::run:1", DisplayID: "ab12cd34", Workflow: "remove", State: "parked", Activity: "trash:backend"}
	moving := item("tools/moving", false)
	moving.Run = view.RunRow{ID: "qid::run:3", DisplayID: "ij90kl12", Workflow: "migrate", State: "running", Activity: "move"}
	archived := item("data/archiving", false)
	archived.Archived = true
	archived.Run = view.RunRow{ID: "qid::run:2", DisplayID: "ef56gh78", Workflow: "archive", State: "interrupted", Activity: "stop"}
	settle(&archived)
	items = sorted(append(items, parked, moving, archived))
	m, _ := newModel(t, items)
	text := strings.Join(listText(m), "\n")
	for _, want := range []string{"NO SESSION · 3", "backend/parked", "⚠ remove parked", "tools/moving", "⚠ migrate running",
		"ARCHIVED · 1", "data/archiving", "⚠ archive interrupted", "1 more (. to show)"} {
		if !strings.Contains(text, want) {
			t.Errorf("before . the list lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "backend/no-session") {
		t.Errorf("a task with no session and no run shows before . is pressed:\n%s", text)
	}
}
