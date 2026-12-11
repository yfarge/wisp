package pick

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-status/status"
)

func rowWith(m *Model, text string) string {
	for _, l := range listText(m) {
		if strings.Contains(l, text) {
			return l
		}
	}
	return ""
}

func TestPickerRowShowsTheOutcomeAfterTheName(t *testing.T) { // under it, on the row's second line
	it := item("feat", true, agent("1", status.Working, time.Minute))
	it.Outcome = "Retire the exclusion"
	settle(&it)
	m, _ := newModel(t, []view.Item{it})
	lines := listText(m)
	name, outcome := -1, -1
	for i, l := range lines {
		if strings.Contains(l, "feat") && name < 0 {
			name = i
		}
		if strings.Contains(l, "Retire the exclusion") {
			outcome = i
		}
	}
	if name < 0 || outcome != name+1 {
		t.Errorf("want the outcome on the line under the name:\n%s", strings.Join(lines, "\n"))
	}
}

func TestPickerRowFallsBackToTheAgentTitleDimmed(t *testing.T) {
	it := item("feat", true, agent("1", status.Working, time.Minute))
	if text, dimmed := aboutOrFallback(&it); text != "title 1" || !dimmed {
		t.Errorf("fallback = %q, %v, want the first agent's title, dimmed", text, dimmed)
	}
	it.Outcome = "Mine"
	settle(&it)
	if text, dimmed := aboutOrFallback(&it); text != "Mine" || dimmed {
		t.Errorf("with an outcome: %q, %v", text, dimmed)
	}
	m, _ := newModel(t, []view.Item{item("feat", true, agent("1", status.Working, time.Minute))})
	if rowWith(m, "title 1") == "" {
		t.Errorf("want the first agent's title under the name:\n%s", strings.Join(listText(m), "\n"))
	}
}

func TestPickerSearchMatchesTheOutcome(t *testing.T) {
	a := item("feat", true)
	a.Outcome = "Retire the exclusion"
	settle(&a)
	b := item("other", true)
	m, _ := newModel(t, []view.Item{a, b})
	press(m, "/")
	typed(m, "exclusion")
	if rowWith(m, "feat") == "" || rowWith(m, "other") != "" {
		t.Errorf("filter by outcome:\n%s", strings.Join(listText(m), "\n"))
	}
}

// The list never takes more than half the screen, so the detail pane keeps
// the other half.
func TestALongOutcomeIsTruncatedToTheRow(t *testing.T) {
	it := item("feat", true, agent("1", status.Working, time.Minute))
	it.Outcome = strings.Repeat("long ", 40)
	settle(&it)
	m, _ := newModel(t, []view.Item{it}) // 120 columns
	lines := listText(m)
	for _, l := range lines[:len(lines)-1] { // not the bottom line
		if len([]rune(l)) > 60 {
			t.Errorf("row %q is wider than half the screen", l)
		}
	}
}

// A wide screen fits an outcome of the length the wisp skill allows (about
// 80 characters) on one line.
func TestTheListWidensToFitTheLongestOutcome(t *testing.T) {
	it := item("feat", true, agent("1", status.Working, time.Minute))
	it.Outcome = "Stop big-export timeouts, show progress bar · PR #41270 open, building UI" // 73
	settle(&it)
	m, _ := newModel(t, []view.Item{it})
	m.Update(tea.WindowSizeMsg{Width: 196, Height: 30})
	if rowWith(m, it.Outcome) == "" {
		t.Errorf("the outcome isn't shown whole at 196 columns:\n%s", strings.Join(listText(m), "\n"))
	}
}

// Short outcomes leave the list at its usual width, not a narrow one.
func TestShortOutcomesKeepTheUsualListWidth(t *testing.T) {
	it := item("feat", true, agent("1", status.Working, time.Minute))
	it.Outcome = "Fix it"
	settle(&it)
	m, _ := newModel(t, []view.Item{it}) // 120 columns: the usual width is 34
	if got := m.listWidth(); got != 34 {
		t.Errorf("list width = %d, want 34", got)
	}
}

func TestTheOutcomeIsReadableAtNormalWidthWithARealisticName(t *testing.T) {
	it := item("ENG-3794-exclude", true, agent("1", status.Working, time.Minute))
	it.Outcome = "Retire the exclusion"
	settle(&it)
	m, _ := newModel(t, []view.Item{it}) // 120 columns
	if line := rowWith(m, "Retire the exclusion"); line == "" {
		t.Errorf("the outcome isn't shown whole at 120 columns:\n%s", strings.Join(listText(m), "\n"))
	}
}

func TestTheFallbackTitleShowsOnASecondLineToo(t *testing.T) {
	it := item("ENG-3794-exclude", true, agent("1", status.Working, time.Minute))
	m, _ := newModel(t, []view.Item{it})
	if rowWith(m, "title 1") == "" {
		t.Errorf("the agent's title isn't shown:\n%s", strings.Join(listText(m), "\n"))
	}
}

func TestTheSelectedTwoLineRowStaysInViewWhenScrolling(t *testing.T) {
	var items []view.Item
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		it := item("task-"+n, true, agent(n, status.Working, time.Minute))
		it.Outcome = "outcome of " + n
		settle(&it)
		items = append(items, it)
	}
	m, _ := newModel(t, items)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 9}) // room for about 4 rows of two lines
	for i := 0; i < len(items)-1; i++ {
		press(m, "j")
	}
	if rowWith(m, "task-h") == "" || rowWith(m, "outcome of h") == "" {
		t.Errorf("the last row isn't fully in view:\n%s", strings.Join(listText(m), "\n"))
	}
}

func TestNoUserFacingTextSaysWorkspace(t *testing.T) {
	m, _ := newModel(t, sample())
	for _, text := range []string{m.View(), helpText()} {
		if strings.Contains(strings.ToLower(ansi.Strip(text)), "workspace") {
			t.Errorf("the picker says workspace:\n%s", ansi.Strip(text))
		}
	}
	empty, _ := newModel(t, nil)
	if strings.Contains(strings.ToLower(empty.View()), "workspace") {
		t.Error("the empty picker says workspace")
	}
}

func TestViewIndentsASubTask(t *testing.T) {
	p := nestedItem("P", "", agent("p", status.Working, time.Minute))
	c := nestedItem("C", "P", agent("c", status.Working, 5*time.Minute))
	p.Outcome, c.Outcome = "parent outcome", "child outcome"
	settle(&p)
	settle(&c)
	items := []view.Item{p, c}
	items = sorted(items)
	m, _ := newModel(t, items)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 30})
	lines := listText(m)
	pi, ci := -1, -1
	for i, l := range lines {
		switch {
		case strings.Contains(l, " P "):
			pi = i
		case strings.Contains(l, " C "):
			ci = i
		}
	}
	if pi < 0 || ci < 0 {
		t.Fatalf("rows missing:\n%s", strings.Join(lines, "\n"))
	}
	pl, cl := lines[pi], lines[ci]
	if strings.Index(cl, "C")-strings.Index(pl, "P") != 2 {
		t.Errorf("C should be two columns right of P:\n%s\n%s", pl, cl)
	}
	if len([]rune(pl)) != len([]rune(cl)) {
		t.Errorf("age columns out of line:\n%s\n%s", pl, cl)
	}
	if strings.Index(lines[ci+1], "child") != strings.Index(lines[pi+1], "parent")+2 {
		t.Errorf("second line should sit two more columns in:\n%s\n%s", lines[pi+1], lines[ci+1])
	}
}

// A sub task's long name and outcome are cut to the list's width, with the
// indent counted, so neither wraps and the age stays in its column.
func TestViewCutsALongSubTaskToTheList(t *testing.T) {
	p := nestedItem("P", "", agent("p", status.Working, time.Minute))
	c := nestedItem("C-"+strings.Repeat("n", 70), "P", agent("c", status.Working, 5*time.Minute))
	c.Outcome = "child " + strings.Repeat("outcome ", 20)
	settle(&c)
	items := []view.Item{p, c}
	items = sorted(items)
	m, _ := newModel(t, items)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	lw := m.listWidth()
	if lw != 40 {
		t.Fatalf("listWidth = %d, want the cap, half of 80", lw)
	}
	lines := listText(m)
	pi, ci := -1, -1
	for i, l := range lines {
		switch {
		case strings.Contains(l, " P "):
			pi = i
		case strings.Contains(l, " C-n"):
			ci = i
		}
	}
	if pi < 0 || ci < 0 || ci+1 >= len(lines) {
		t.Fatalf("rows missing:\n%s", strings.Join(lines, "\n"))
	}
	name, outcome := lines[ci], lines[ci+1]
	if !strings.Contains(name, "…") || ansi.StringWidth(name) > lw || ansi.StringWidth(name) != ansi.StringWidth(lines[pi]) {
		t.Errorf("C's name line should be cut, within %d, its age under P's:\n%s\n%s", lw, lines[pi], name)
	}
	if !strings.HasPrefix(outcome, "     child") || !strings.HasSuffix(outcome, "…") || ansi.StringWidth(outcome) > lw {
		t.Errorf("C's outcome should sit two columns in and be cut within %d:\n%s", lw, outcome)
	}
}

func TestAMarkedTaskShowsWhyItsReady(t *testing.T) {
	it := item("feat", true, agent("1", status.Working, time.Minute))
	it.Outcome = "Retire the exclusion"
	settle(&it)
	it.DoneReason, it.DoneAt = "the PR merged", now.Add(-2*time.Hour)
	m, _ := newModel(t, []view.Item{it})
	lines := listText(m)
	name := -1
	for i, l := range lines {
		if strings.Contains(l, "feat") && name < 0 {
			name = i
		}
	}
	if name < 0 || name+1 >= len(lines) || !strings.Contains(lines[name+1], "ready to remove: the PR merged") {
		t.Errorf("want the reason on the second line:\n%s", strings.Join(lines, "\n"))
	}
	if rowWith(m, "Retire the exclusion") != "" {
		t.Errorf("the reason replaces the outcome line:\n%s", strings.Join(lines, "\n"))
	}
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "ready to remove: the PR merged · 2h") {
		t.Errorf("detail lacks the reason and its age:\n%s", view)
	}
}

func TestConfirmingRemoveNamesTheReason(t *testing.T) {
	it := item("feat", true)
	it.DoneReason, it.DoneAt = "the PR merged", now.Add(-time.Hour)
	m, _ := newModel(t, []view.Item{it})
	press(m, "x")
	want := " remove feat? ready: the PR merged; its worktree and session go; the branch stays  [y/N]"
	if got := bottomLine(m); strings.TrimRight(got, " ") != want {
		t.Errorf("line = %q, want %q", got, want)
	}
}

func TestAnUnmarkedTasksConfirmationIsUnchanged(t *testing.T) {
	m, _ := newModel(t, []view.Item{item("feat", true)})
	press(m, "x")
	want := " remove feat? its worktree and session go; the branch stays  [y/N]"
	if got := bottomLine(m); strings.TrimRight(got, " ") != want {
		t.Errorf("line = %q, want %q", got, want)
	}
}

// A marked sub task's reason sits under its name, indented with it, and is
// cut within the list.
func TestAMarkedSubTaskShowsWhyItsReadyIndented(t *testing.T) {
	p := nestedItem("P", "", agent("p", status.Working, time.Minute))
	c := nestedItem("C", "P", agent("c", status.Working, 5*time.Minute))
	c.DoneReason, c.DoneAt = "merged "+strings.Repeat("reason ", 20), now.Add(-time.Hour)
	items := []view.Item{p, c}
	items = sorted(items)
	m, _ := newModel(t, items)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	lw := m.listWidth()
	lines := listText(m)
	ci := -1
	for i, l := range lines {
		if strings.Contains(l, " C ") {
			ci = i
		}
	}
	if ci < 0 || ci+1 >= len(lines) {
		t.Fatalf("C's row is missing:\n%s", strings.Join(lines, "\n"))
	}
	second := lines[ci+1]
	if !strings.HasPrefix(second, "     ready to remove: merged") || !strings.HasSuffix(second, "…") || ansi.StringWidth(second) > lw {
		t.Errorf("C's reason should sit two columns in and be cut within %d:\n%s", lw, second)
	}
}

// A long reason is cut so the confirmation still ends in [y/N].
func TestConfirmingRemoveCutsALongReason(t *testing.T) {
	it := item("feat", true)
	it.DoneReason, it.DoneAt = "the PR merged "+strings.Repeat("and more ", 30), now.Add(-time.Hour)
	m, _ := newModel(t, []view.Item{it})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	press(m, "x")
	got := strings.TrimRight(bottomLine(m), " ")
	if !strings.HasPrefix(got, " remove feat? ready: the PR merged and more") || !strings.HasSuffix(got, "…; its worktree and session go; the branch stays  [y/N]") || ansi.StringWidth(got) > 100 {
		t.Errorf("line = %q, want the reason cut and [y/N] within 100 columns", got)
	}
}

// A task with an unfinished run shows `⚠ <workflow> <state>` in place of
// its outcome line, and its detail pane has the run row (Decision 28).
func TestPickerRowShowsAParkedRun(t *testing.T) {
	it := item("feat", false)
	it.Outcome = "Retire the exclusion"
	settle(&it)
	it.Run = view.RunRow{ID: "qid::run:1", DisplayID: "ab12cd34", Workflow: "remove", State: "parked",
		Activity: "trash:backend", Reason: "conflict: backend has changes", Since: now.Add(-time.Hour)}
	m, _ := newModel(t, []view.Item{it})
	press(m, ".") // a task with no session is under "more"
	if sel := m.Selected(); sel == nil || sel.Name != "feat" {
		t.Fatalf("selected %+v, want feat", sel)
	}
	lines := listText(m)
	name := -1
	for i, l := range lines {
		if strings.Contains(l, "feat") && name < 0 {
			name = i
		}
	}
	if name < 0 || name+1 >= len(lines) || strings.TrimSpace(lines[name+1]) != "⚠ remove parked" {
		t.Errorf("want ⚠ remove parked on the second line:\n%s", strings.Join(lines, "\n"))
	}
	if rowWith(m, "Retire the exclusion") != "" {
		t.Errorf("the run replaces the outcome line:\n%s", strings.Join(lines, "\n"))
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 30}) // so the run row fits one line
	frame := ansi.Strip(m.View())
	if want := "run        remove parked at trash:backend (wisp workflow show ab12cd34): conflict: backend has changes"; !strings.Contains(frame, want) {
		t.Errorf("the detail pane lacks %q:\n%s", want, frame)
	}

	// A task with no run shows its outcome, and no run row.
	it.Run = view.RunRow{}
	m, _ = newModel(t, []view.Item{it})
	press(m, ".")
	if rowWith(m, "Retire the exclusion") == "" || strings.Contains(ansi.Strip(m.View()), "⚠") {
		t.Errorf("with no run:\n%s", ansi.Strip(m.View()))
	}
}

// The detail pane's run row wraps to three lines at most: the command
// that shows the run comes before the reason, so a long reason can't cut
// it, and a reason's line breaks are spaces.
func TestTheRunRowKeepsItsCommandBeforeALongReason(t *testing.T) {
	it := item("feat", false)
	it.Run = view.RunRow{ID: "qid::run:1", DisplayID: "ab12cd34", Workflow: "remove", State: "parked",
		Activity: "trash:backend", Reason: "conflict:\n" + strings.Repeat("backend has changes you haven't committed ", 12),
		Since: now.Add(-time.Hour)}
	m, _ := newModel(t, []view.Item{it})
	frame := ansi.Strip(m.View())
	if !strings.Contains(frame, "(wisp workflow show ab12cd34): conflict:") {
		t.Errorf("the run row lacks its command, then the reason on one line:\n%s", frame)
	}
}
