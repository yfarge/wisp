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

	"wisp/lib/wire"
)

type fakeActions struct {
	calls    []string
	dirty    int
	unpushed int
	checkErr error
	leaveErr error
}

func (f *fakeActions) Switch(it *wire.Task, pane string) error {
	f.calls = append(f.calls, "switch "+it.Session+" "+pane)
	return nil
}
func (f *fakeActions) Start(it *wire.Task) error {
	f.calls = append(f.calls, "start "+it.Name)
	return nil
}
func (f *fakeActions) Leave() error { f.calls = append(f.calls, "leave"); return f.leaveErr }
func (f *fakeActions) Remove(it *wire.Task) error {
	f.calls = append(f.calls, "remove "+it.Name)
	return nil
}
func (f *fakeActions) Rerun(it *wire.Task) error {
	f.calls = append(f.calls, "setup "+it.Name)
	return nil
}
func (f *fakeActions) Archive(it *wire.Task) error {
	f.calls = append(f.calls, "archive "+it.Name)
	return nil
}
func (f *fakeActions) Unsaved(*wire.Task) (int, int, error) { return f.dirty, f.unpushed, f.checkErr }
func (f *fakeActions) Create(from *wire.Task, name string) error {
	f.calls = append(f.calls, "create "+name+" from "+from.Name)
	return nil
}

var now = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// item is a task with one repo, as Assemble makes it, whose id is
// qid::task:<name>. A name repo/branch names its repo and branch.
func item(name string, live bool, agents ...wire.TaskAgent) wire.Task {
	repo, branch, _ := strings.Cut(name, "/")
	it := wire.Task{ID: "qid::task:" + name, Name: name, Session: name, Live: live, Agents: agents,
		Repos: []wire.TaskRepo{{Repo: repo, Name: branch, Branch: branch, Created: now.Add(-48 * time.Hour)}}}
	settle(&it)
	return it
}

// settle sets what Assemble derives from the rest of an Item, by the
// owners' rules, spelled out here: a stopped task has no agents; each
// agent's glyph and words; agents come most urgent first; then its
// attention, urgency, since and line.
func settle(it *wire.Task) {
	if !it.Live {
		it.Agents = nil
	}
	for i := range it.Agents {
		a := &it.Agents[i]
		a.Glyph, a.Said = glyphOf(a.Status, a.Reason), saidOf(a.Status, a.Reason)
	}
	sort.SliceStable(it.Agents, func(i, j int) bool {
		a, b := it.Agents[i], it.Agents[j]
		return before(a.Status, a.Since, b.Status, b.Since)
	})
	it.Attention = ""
	if it.Live && !it.Archived {
		it.Attention = wire.StatusIdle
		if len(it.Agents) > 0 {
			it.Attention = it.Agents[0].Status
		}
	}
	it.Urgency = rank(it.Attention)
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

// rank is an attention's urgency, the most urgent 0; none, or any other
// status, is 4.
func rank(s string) int {
	switch s {
	case wire.StatusNeedsYou:
		return 0
	case wire.StatusDone:
		return 1
	case wire.StatusWorking:
		return 2
	case wire.StatusIdle:
		return 3
	}
	return 4
}

// before reports whether status a, since aSince, comes before b: the more
// urgent first; for two of the same, the longest waiting first for needs
// you, the most recent first otherwise.
func before(a string, aSince time.Time, b string, bSince time.Time) bool {
	if rank(a) != rank(b) {
		return rank(a) < rank(b)
	}
	if a == wire.StatusNeedsYou {
		return aSince.Before(bSince)
	}
	return aSince.After(bSince)
}

// glyphOf is an agent's glyph: ! approval, ? question, ✗ another need,
// ✓ done, ● working, nothing for idle and none.
func glyphOf(s, reason string) string {
	switch s {
	case wire.StatusNeedsYou:
		switch reason {
		case wire.ReasonApproval:
			return "!"
		case wire.ReasonQuestion:
			return "?"
		}
		return "✗"
	case wire.StatusDone:
		return "✓"
	case wire.StatusWorking:
		return "●"
	}
	return ""
}

// saidOf is an agent's status in words, as info prints it.
func saidOf(s, reason string) string {
	switch s {
	case wire.StatusNone:
		return "no status"
	case wire.StatusNeedsYou:
		if reason != "" {
			return "needs you (" + reason + ")"
		}
		return "needs you"
	}
	return strings.ReplaceAll(s, "_", " ")
}

// sorted puts items in Assemble's order (Decision 6): archived last, then
// by attention and since as before orders them, then by name.
func sorted(items []wire.Task) []wire.Task {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Archived != b.Archived {
			return !a.Archived
		}
		if a.Urgency != b.Urgency || !a.Since.Equal(b.Since) {
			return before(a.Attention, a.Since, b.Attention, b.Since)
		}
		return a.Name < b.Name
	})
	return items
}

// named is the item called name in items.
func named(t *testing.T, items []wire.Task, name string) *wire.Task {
	t.Helper()
	for i := range items {
		if items[i].Name == name {
			return &items[i]
		}
	}
	t.Fatalf("no item %s", name)
	return nil
}

func agent(window string, s string, ago time.Duration) wire.TaskAgent {
	return wire.TaskAgent{Pane: "p-" + window, TmuxPane: "%" + window, Window: window, Status: s, Glyph: glyphOf(s, ""), Said: saidOf(s, ""), Since: now.Add(-ago), Title: "title " + window}
}

func sample() []wire.Task {
	return sorted([]wire.Task{
		item("backend/idle-one", true, agent("1", wire.StatusIdle, 3*time.Hour)),
		item("backend/waiting", true, agent("2", wire.StatusNeedsYou, 10*time.Minute), agent("3", wire.StatusWorking, time.Minute)),
		item("frontend/busy", true, agent("4", wire.StatusWorking, 2*time.Minute)),
		item("frontend/old-wait", true, agent("5", wire.StatusNeedsYou, time.Hour)),
		item("backend/no-session", false),
		item("data/finished", true, agent("6", wire.StatusDone, 5*time.Minute)),
	})
}

func newModel(t *testing.T, items []wire.Task) (*Model, *fakeActions) {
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
	finished.Agents[0].Status = wire.StatusWorking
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
	items := sorted([]wire.Task{
		item("newer-wait", true, agent("1", wire.StatusNeedsYou, 10*time.Minute)),
		item("older-wait", true, agent("2", wire.StatusNeedsYou, time.Hour)),
		item("newer-done", true, agent("3", wire.StatusDone, 5*time.Minute)),
		item("older-done", true, agent("4", wire.StatusDone, 2*time.Hour)),
		item("busy", true, agent("5", wire.StatusWorking, 3*time.Hour)),
	})
	m, _ := newModel(t, items)
	press(m, "G")
	for _, want := range []string{"older-wait", "newer-wait", "older-done", "newer-done"} {
		press(m, "n")
		if got := m.Selected().Name; got != want {
			t.Fatalf("n went to %q, want %q", got, want)
		}
		dealt := named(t, items, want)
		dealt.Agents[0].Status = wire.StatusWorking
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
	named(t, items, "frontend/old-wait").Repos[0].Setup = wire.TaskSetup{State: "succeeded", Stale: true, Rerun: true}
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
	typed(m, "cache-tab")
	press(m, "enter")
	if len(acts.calls) != 1 || acts.calls[0] != "create cache-tab from frontend/old-wait" {
		t.Errorf("calls = %q", acts.calls)
	}
}

func TestDetailShowsTheAgentsWithRecapOrLastExchange(t *testing.T) {
	items := sample()
	w := items[1] // backend/waiting
	w.Agents[0].Recap, w.Agents[0].RecapAt = "Moved the webhooks.", now.Add(-time.Minute)
	w.Agents[1].LastPrompt, w.Agents[1].LastReply = "why?", "because."
	w.Agents[0].Reason = wire.ReasonApproval
	settle(&items[1])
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
	paste(m, "show-usage", true)
	press(m, "enter")
	if len(acts.calls) != 1 || !strings.Contains(acts.calls[0], "show-usage") {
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
	tk := item("cache-tab", true)
	tk.Repos = []wire.TaskRepo{
		{Repo: "backend", Branch: "cache-tab", Setup: wire.TaskSetup{State: "failed", Failed: true, Rerun: true}},
		{Repo: "frontend", Branch: "cache-tab", Setup: wire.TaskSetup{State: "succeeded"}},
		{Repo: "data", Branch: "cache-tab", Setup: wire.TaskSetup{State: "running", Running: true}},
	}
	m, _ := newModel(t, []wire.Task{tk})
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
		m.SetItems([]wire.Task{item("backend/live", true), item("backend/stopped", false)})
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
	m, acts := newModel(t, []wire.Task{gone})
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
// remove (or resume) it's running: the restart waits for it. The feed's
// Restart (wispd runs another build) and Options.Restart (a newer wisp is
// on disk), checked on each tick, both wait the same way.
func TestARestartFromTheFeedWaitsForActionsInFlight(t *testing.T) {
	quits := func(cmd tea.Cmd) bool {
		if cmd == nil {
			return false
		}
		_, ok := cmd().(tea.QuitMsg)
		return ok
	}

	m, _, _ := feedModel(t, Options{Serve: true})
	_, archive := m.Update(key("a")) // in flight until its command returns
	if m.Update(Feed{Restart: true}); m.Restart() {
		t.Error("the feed's restart restarted with an archive in flight")
	}
	if _, cmd := m.Update(archive()); !quits(cmd) || !m.Restart() {
		t.Error("the archive's end didn't restart the picker")
	}

	onDisk := false
	m, _, _ = feedModel(t, Options{Serve: true, Restart: func() bool { return onDisk }})
	_, archive = m.Update(key("a"))
	onDisk = true
	if _, cmd := m.Update(tickMsg{}); cmd == nil || m.Restart() {
		t.Errorf("a tick with a newer wisp on disk and an archive in flight: restarted %v, next tick %v; want no restart, the next tick", m.Restart(), cmd != nil)
	}
	if _, cmd := m.Update(archive()); !quits(cmd) || !m.Restart() {
		t.Error("the archive's end didn't restart the picker for the newer wisp on disk")
	}

	m, _, _ = feedModel(t, Options{Serve: true, Restart: func() bool { return true }})
	if _, cmd := m.Update(tickMsg{}); !quits(cmd) || !m.Restart() {
		t.Error("a tick with a newer wisp on disk and nothing in flight didn't restart the picker")
	}
}

// With no session, setup would run hidden inside the picker: s says to
// start the worktree, whose session runs setup in its window.
func TestRerunSetupNeedsARunningSession(t *testing.T) {
	it := item("backend/no-session", false)
	it.Repos[0].Setup = wire.TaskSetup{State: "failed", Failed: true, Rerun: true}
	m, acts := newModel(t, []wire.Task{it})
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
	it := item("backend/feat", true, agent("1", wire.StatusWorking, time.Minute))
	it.Repos[0].Setup = wire.TaskSetup{State: "running", Running: true, Stale: true}
	m, _ := newModel(t, []wire.Task{it})
	if strings.Contains(bottomLine(m), "s rerun setup") {
		t.Errorf("bottom line %q offers s while setup runs", bottomLine(m))
	}
	if l := lineWith(detailLines(m), "backend "); !strings.Contains(l, "setup running") {
		t.Errorf("repo line %q doesn't say setup is running", l)
	}

	it.Repos[0].Setup = wire.TaskSetup{State: "succeeded", Stale: true, Rerun: true}
	m, _ = newModel(t, []wire.Task{it})
	if !strings.Contains(bottomLine(m), "s rerun setup") {
		t.Errorf("bottom line %q doesn't offer s for stale setup", bottomLine(m))
	}
}

// prefix + s (F12 to a serving picker) selects the worktree you opened
// the picker from; from a session that isn't one, the first row.
func TestOpeningThePickerSelectsWhereYouCameFrom(t *testing.T) {
	from := "backend/waiting"
	m := New(Options{Serve: true, Actions: &fakeActions{}, Now: func() time.Time { return now },
		From: func() string { return from }})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(Feed{List: &List{Items: sample()}})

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

// subTask makes a running task for the sub task tests: id is its task id and
// its name, parent its parent's id.
func subTask(id, parent string, agents ...wire.TaskAgent) wire.Task {
	it := item(id, true, agents...)
	it.ID, it.ParentID = id, parent
	return it
}

// rowsText is the list's rows: "# <header>" for a section's header, a
// task's name, then " ↳ <parent>" when its row names its parent, and
// "+<n>" for the collapsed line.
func rowsText(rows []row) []string {
	var out []string
	for _, r := range rows {
		switch {
		case r.header != "":
			out = append(out, "# "+r.header)
		case r.more > 0:
			out = append(out, fmt.Sprintf("+%d", r.more))
		case r.parent != "":
			out = append(out, r.it.Name+" ↳ "+r.parent)
		default:
			out = append(out, r.it.Name)
		}
	}
	return out
}

// subTasks is P, idle, with sub tasks C, which needs you, and E, done; D,
// working, is C's sub task. U needs you and has no parent.
func subTasks() []wire.Task {
	return sorted([]wire.Task{
		subTask("P", ""),
		subTask("C", "P", agent("c", wire.StatusNeedsYou, 2*time.Hour)),
		subTask("D", "C", agent("d", wire.StatusWorking, time.Minute)),
		subTask("E", "P", agent("e", wire.StatusDone, time.Minute)),
		subTask("U", "", agent("u", wire.StatusNeedsYou, 3*time.Hour)),
	})
}

// Every task sits in the section of its own status, in Assemble's order,
// and a header counts only the tasks in its section. A sub task whose
// parent is running names it.
func TestASubTaskSitsInItsOwnSectionAndNamesItsLiveParent(t *testing.T) {
	m, _ := newModel(t, subTasks())
	want := []string{"# NEEDS YOU · 2", "U", "C ↳ P", "# DONE · 1", "E ↳ P", "# WORKING · 1", "D ↳ C", "# IDLE · 1", "P"}
	if got := rowsText(m.rows()); !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %q\nwant %q", got, want)
	}
}

// An idle parent whose sub task is done sits under IDLE, not DONE, and
// DONE counts only the sub task.
func TestAParentAndItsSubTaskSitInTheirOwnSections(t *testing.T) {
	p := subTask("P", "")
	c := subTask("C", "P", agent("c", wire.StatusDone, time.Minute))
	m, _ := newModel(t, sorted([]wire.Task{p, c}))
	want := []string{"# DONE · 1", "C ↳ P", "# IDLE · 1", "P"}
	if got := rowsText(m.rows()); !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %q\nwant %q", got, want)
	}
}

// A sub task whose parent has no session names no parent. Its own sub task,
// whose parent is running, still names it.
func TestASubTaskOfAStoppedParentNamesNoParent(t *testing.T) {
	items := subTasks()
	p := named(t, items, "P")
	p.Live = false
	settle(p)
	m, _ := newModel(t, sorted(items))
	want := []string{"# NEEDS YOU · 2", "U", "C", "# DONE · 1", "E", "# WORKING · 1", "D ↳ C", "+1"}
	if got := rowsText(m.rows()); !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %q\nwant %q", got, want)
	}
	press(m, ".")
	want = []string{"# NEEDS YOU · 2", "U", "C", "# DONE · 1", "E", "# WORKING · 1", "D ↳ C", "# NO SESSION · 1", "P"}
	if got := rowsText(m.rows()); !reflect.DeepEqual(got, want) {
		t.Errorf("rows with . = %q\nwant %q", got, want)
	}
}

// A sub task whose parent is archived names no parent. The archived task
// sits under ARCHIVED, and names its own parent, which is running.
func TestASubTaskOfAnArchivedParentNamesNoParent(t *testing.T) {
	items := subTasks()
	c := named(t, items, "C")
	c.Live, c.Archived = false, true
	settle(c)
	m, _ := newModel(t, sorted(items))
	press(m, ".")
	want := []string{"# NEEDS YOU · 1", "U", "# DONE · 1", "E ↳ P", "# WORKING · 1", "D", "# IDLE · 1", "P", "# ARCHIVED · 1", "C ↳ P"}
	if got := rowsText(m.rows()); !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %q\nwant %q", got, want)
	}
}

// A sub task whose parent / filters out names no parent.
func TestASubTaskWhoseParentIsFilteredOutNamesNoParent(t *testing.T) {
	m, _ := newModel(t, subTasks())
	m.filter = "C"
	if got, want := rowsText(m.rows()), []string{"# NEEDS YOU · 1", "C"}; !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %q, want %q", got, want)
	}
}

// rowsWithoutParents is what rows() gives from sorted items when no task
// has a parent: a header where the section changes, then each item.
func rowsWithoutParents(sorted []wire.Task, showAll bool) []string {
	sectionOf := func(it wire.Task) (string, string) {
		switch {
		case it.Archived:
			return "archived", "ARCHIVED"
		case it.Attention == "":
			return "none", "NO SESSION"
		}
		return it.Attention, sectionNames[it.Attention]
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
		out = append(out, it.Name)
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
	if got, want := rowsText(m.rows()), rowsWithoutParents(items, false); !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %v\nwant %v", got, want)
	}
	press(m, ".")
	if got, want := rowsText(m.rows()), rowsWithoutParents(items, true); !reflect.DeepEqual(got, want) {
		t.Errorf("rows with . = %v\nwant %v", got, want)
	}
}

// Parent links that loop still list each task once, in Assemble's order,
// each naming its parent. A task that is its own parent names none.
func TestRowsPlaceEachItemOfACycleOnce(t *testing.T) {
	working := func(id, parent string, ago time.Duration) wire.Task {
		return subTask(id, parent, agent(strings.ToLower(id), wire.StatusWorking, ago))
	}
	for _, c := range []struct {
		name  string
		items []wire.Task
		want  []string
	}{
		{"two", []wire.Task{working("A", "B", time.Minute), working("B", "A", 2*time.Minute)},
			[]string{"# WORKING · 2", "A ↳ B", "B ↳ A"}},
		{"three", []wire.Task{working("A", "B", time.Minute), working("B", "C", 2*time.Minute), working("C", "A", 3*time.Minute)},
			[]string{"# WORKING · 3", "A ↳ B", "B ↳ C", "C ↳ A"}},
		{"three with a tail", []wire.Task{working("A", "B", time.Minute), working("B", "C", 2*time.Minute),
			working("C", "A", 3*time.Minute), working("D", "A", 4*time.Minute)},
			[]string{"# WORKING · 4", "A ↳ B", "B ↳ C", "C ↳ A", "D ↳ A"}},
		{"its own parent", []wire.Task{working("S", "S", time.Minute), working("T", "S", 2*time.Minute)},
			[]string{"# WORKING · 2", "S", "T ↳ S"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, _ := newModel(t, sorted(c.items))
			if got := rowsText(m.rows()); !reflect.DeepEqual(got, c.want) {
				t.Errorf("rows = %q, want %q", got, c.want)
			}
		})
	}
}

// enter and x act on a sub task's own task, not its parent's.
func TestEnterAndRemoveActOnASubTasksOwnTask(t *testing.T) {
	m, acts := newModel(t, subTasks())
	press(m, "j") // U, then C
	if got := m.Selected().Name; got != "C" {
		t.Fatalf("selected %q, want C: rows %q", got, rowsText(m.rows()))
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
	bare := wire.Task{Name: "bare", Session: "bare", Live: true}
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

// A task with an unfinished run shows before . is pressed, though it has
// no session or is archived: a parked remove, archive or migrate lives
// there, and the picker is where you see it. A run that is parked, busy
// or interrupted shows its row, as it does for a task with a session.
func TestATaskWithARunIsNeverHidden(t *testing.T) {
	items := sample()
	parked := item("backend/parked", false)
	parked.Run = wire.TaskRun{ID: "qid::run:1", DisplayID: "ab12cd34", Workflow: "remove", State: "parked", Activity: "trash:backend"}
	moving := item("tools/moving", false)
	moving.Run = wire.TaskRun{ID: "qid::run:3", DisplayID: "ij90kl12", Workflow: "migrate", State: "running", Activity: "move"}
	archived := item("data/archiving", false)
	archived.Archived = true
	archived.Run = wire.TaskRun{ID: "qid::run:2", DisplayID: "ef56gh78", Workflow: "archive", State: "interrupted", Activity: "stop"}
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

// feedModel is a picker on a 120×30 screen whose rows came from a Feed of
// sample(), with fake actions, a feed channel nobody writes to, and opt's
// Serve, From and Restart. Its clock is opt.Now, or now.
func feedModel(t *testing.T, opt Options) (*Model, *fakeActions, chan Feed) {
	t.Helper()
	acts := &fakeActions{}
	feed := make(chan Feed)
	opt.Actions, opt.Feed = acts, feed
	if opt.Now == nil {
		opt.Now = func() time.Time { return now }
	}
	m := New(opt)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	if cmd := m.Init(); cmd == nil {
		t.Fatal("Init returned no command: no tick, no wait on the feed")
	}
	if _, cmd := m.Update(Feed{List: &List{Items: sample()}}); cmd == nil {
		t.Fatal("a Feed returned no command: it doesn't wait for the next")
	}
	return m, acts, feed
}

// A list replaces the rows, and the selection stays on its task, which
// moved to another section.
func TestAFeedReplacesTheRowsAndKeepsTheSelection(t *testing.T) {
	m, _, _ := feedModel(t, Options{})
	press(m, "j", "j", "j") // old-wait → waiting → finished → busy
	if got := m.Selected().Name; got != "frontend/busy" {
		t.Fatalf("selected %q, want frontend/busy", got)
	}
	items := sample()
	busy := named(t, items, "frontend/busy")
	busy.Agents[0].Status = wire.StatusNeedsYou
	settle(busy)
	m.Update(Feed{List: &List{Items: sorted(items)}})
	if got := m.Selected().Name; got != "frontend/busy" {
		t.Errorf("after the list, %q is selected, want frontend/busy", got)
	}
	if text := strings.Join(listText(m), "\n"); !strings.Contains(text, "NEEDS YOU · 3") || strings.Contains(text, "WORKING") {
		t.Errorf("the rows aren't the new list's:\n%s", text)
	}
}

// The selection is kept by the task's id, so a task renamed while
// selected stays selected (Decision 19).
func TestTheSelectionFollowsARenamedTask(t *testing.T) {
	m, _, _ := feedModel(t, Options{})
	press(m, "j") // old-wait → waiting
	if got := m.Selected().Name; got != "backend/waiting" {
		t.Fatalf("selected %q, want backend/waiting", got)
	}
	items := sample()
	waiting := named(t, items, "backend/waiting")
	waiting.Name, waiting.Session = "backend/waiting2", "backend/waiting2"
	m.Update(Feed{List: &List{Items: sorted(items)}})
	if got := m.Selected(); got == nil || got.Name != "backend/waiting2" {
		t.Errorf("after the rename, %v is selected, want backend/waiting2", got)
	}
}

// Before the first list, the list is blank: no "No tasks yet" (Decision 20).
func TestNothingShowsUntilTheFirstList(t *testing.T) {
	m := New(Options{Actions: &fakeActions{}, Feed: make(chan Feed), Now: func() time.Time { return now }})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	if text := ansi.Strip(m.View()); strings.Contains(text, "No tasks yet") {
		t.Errorf("before the first list the picker says there are no tasks:\n%s", text)
	}
	m.Update(Feed{List: &List{}})
	if text := ansi.Strip(m.View()); !strings.Contains(text, "No tasks yet. c creates one.") {
		t.Errorf("after an empty list the picker doesn't say there are no tasks:\n%s", text)
	}
}

// A problem stays in the bottom line past a toast's 4 s, with the rows as
// they were; a Restart alone leaves it; the next list replaces it with its
// own, or none.
func TestAProblemStaysUntilTheNextListAndKeepsTheRows(t *testing.T) {
	clock := now
	m, _, _ := feedModel(t, Options{Now: func() time.Time { return clock }})
	before := rowNames(m)

	m.Update(Feed{Problem: "wispd isn't answering; trying again"})
	clock = clock.Add(10 * time.Second)
	if line := bottomLine(m); !strings.Contains(line, "wispd isn't answering; trying again") {
		t.Errorf("10 s on, the bottom line is %q, want the problem", line)
	}
	if after := rowNames(m); !reflect.DeepEqual(after, before) {
		t.Errorf("rows with a problem = %v, want %v", after, before)
	}
	m.Update(Feed{Restart: true})
	if line := bottomLine(m); !strings.Contains(line, "wispd isn't answering; trying again") {
		t.Errorf("after a Restart alone, the bottom line is %q, want the problem still", line)
	}

	m.Update(Feed{List: &List{Items: sample()}})
	if line := bottomLine(m); strings.Contains(line, "wispd") || !strings.Contains(line, "? keys") {
		t.Errorf("after a list with no problem, the bottom line is %q, want the keys", line)
	}
	m.Update(Feed{List: &List{Items: sample()}, Problem: "wispd: reading tasks: database is locked"})
	if line := bottomLine(m); !strings.Contains(line, "wispd: reading tasks: database is locked") {
		t.Errorf("after a list with a problem, the bottom line is %q, want that problem", line)
	}
}

// prefix + s (F12) shows the rows the picker has, selecting From's row by
// its task id, and returns no command: it asks wispd nothing (Decision 18).
func TestOpeningThePickerAsksWispdNothing(t *testing.T) {
	m, _, _ := feedModel(t, Options{Serve: true, From: func() string { return "backend/waiting" }})
	before := rowNames(m)
	_, cmd := m.Update(key("f12"))
	if cmd != nil {
		t.Error("F12 returned a command; it reads nothing")
	}
	if after := rowNames(m); !reflect.DeepEqual(after, before) {
		t.Errorf("rows after F12 = %v, want %v", after, before)
	}
	if got := m.Selected(); got == nil || got.ID != "qid::task:backend/waiting" {
		t.Errorf("after F12, %v is selected, want qid::task:backend/waiting", got)
	}
}

// prefix + s before a list has From's row (a picker that has just
// restarted, or one opened while wispd is down) keeps From until a list
// that has it arrives, and selects its row then. Moving first drops it.
func TestOpeningThePickerBeforeItsRowArrivesSelectsItWhenItDoes(t *testing.T) {
	m := New(Options{Serve: true, Actions: &fakeActions{}, Feed: make(chan Feed),
		Now: func() time.Time { return now }, From: func() string { return "backend/waiting" }})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	press(m, "f12")

	m.Update(Feed{List: &List{}}) // a list without it: still wanted
	m.Update(Feed{List: &List{Items: sample()}})
	if got := m.Selected(); got == nil || got.ID != "qid::task:backend/waiting" {
		t.Fatalf("after the list with its row, %v is selected, want qid::task:backend/waiting", got)
	}

	press(m, "f12")
	m.Update(Feed{List: &List{Items: sample()[:1]}}) // From's row is gone
	press(m, "j")                                    // you moved: From is no longer wanted
	m.Update(Feed{List: &List{Items: sample()}})
	if got := m.Selected(); got == nil || got.ID == "qid::task:backend/waiting" {
		t.Errorf("after moving, a list with From's row selected %v, want the row you moved to", got)
	}
}

// The tick redraws ages on the picker's own clock, and asks for the next.
func TestTheTickRedrawsAges(t *testing.T) {
	clock := now
	m, _, _ := feedModel(t, Options{Now: func() time.Time { return clock }})
	m.Update(Feed{List: &List{Items: []wire.Task{item("backend/feat", true, agent("1", wire.StatusWorking, 59*time.Second))}}})
	if row := rowWith(m, "backend/feat"); !strings.HasSuffix(row, " now") {
		t.Fatalf("an agent 59 s old reads %q, want now", row)
	}
	clock = clock.Add(2 * time.Minute)
	if _, cmd := m.Update(tickMsg{}); cmd == nil {
		t.Error("the tick doesn't ask for the next")
	}
	if row := rowWith(m, "backend/feat"); !strings.HasSuffix(row, " 2m") {
		t.Errorf("two minutes on, the row reads %q, want 2m", row)
	}
}

// An action's end reads nothing: the rows stay as they were until wispd's
// change brings the next list (Decision 18).
func TestAnActionsEndReadsNothing(t *testing.T) {
	m, acts, _ := feedModel(t, Options{})
	before := rowNames(m)
	_, archive := m.Update(key("a"))
	if _, cmd := m.Update(archive()); cmd != nil {
		t.Error("the archive's end returned a command; it reads nothing")
	}
	if !slices.Equal(acts.calls, []string{"archive frontend/old-wait"}) {
		t.Errorf("calls = %q, want the archive", acts.calls)
	}
	if after := rowNames(m); !reflect.DeepEqual(after, before) {
		t.Errorf("rows after the archive's end = %v, want %v until the next list", after, before)
	}
}
