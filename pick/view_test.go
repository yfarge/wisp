package pick

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"wisp/lib/wire"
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
	it := item("feat", true, agent("1", wire.StatusWorking, time.Minute))
	it.Outcome = "Retire the exclusion"
	settle(&it)
	m, _ := newModel(t, []wire.Task{it})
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
	it := item("feat", true, agent("1", wire.StatusWorking, time.Minute))
	if text, dimmed := aboutOrFallback(&it); text != "title 1" || !dimmed {
		t.Errorf("fallback = %q, %v, want the first agent's title, dimmed", text, dimmed)
	}
	it.Outcome = "Mine"
	settle(&it)
	if text, dimmed := aboutOrFallback(&it); text != "Mine" || dimmed {
		t.Errorf("with an outcome: %q, %v", text, dimmed)
	}
	m, _ := newModel(t, []wire.Task{item("feat", true, agent("1", wire.StatusWorking, time.Minute))})
	if rowWith(m, "title 1") == "" {
		t.Errorf("want the first agent's title under the name:\n%s", strings.Join(listText(m), "\n"))
	}
}

func TestPickerSearchMatchesTheOutcome(t *testing.T) {
	a := item("feat", true)
	a.Outcome = "Retire the exclusion"
	settle(&a)
	b := item("other", true)
	m, _ := newModel(t, []wire.Task{a, b})
	press(m, "/")
	typed(m, "exclusion")
	if rowWith(m, "feat") == "" || rowWith(m, "other") != "" {
		t.Errorf("filter by outcome:\n%s", strings.Join(listText(m), "\n"))
	}
}

// The list never takes more than half the screen, so the detail pane keeps
// the other half.
func TestALongOutcomeIsTruncatedToTheRow(t *testing.T) {
	it := item("feat", true, agent("1", wire.StatusWorking, time.Minute))
	it.Outcome = strings.Repeat("long ", 40)
	settle(&it)
	m, _ := newModel(t, []wire.Task{it}) // 120 columns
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
	it := item("feat", true, agent("1", wire.StatusWorking, time.Minute))
	it.Outcome = "Stop big-export timeouts, show progress bar · PR #41270 open, building UI" // 73
	settle(&it)
	m, _ := newModel(t, []wire.Task{it})
	m.Update(tea.WindowSizeMsg{Width: 196, Height: 30})
	if rowWith(m, it.Outcome) == "" {
		t.Errorf("the outcome isn't shown whole at 196 columns:\n%s", strings.Join(listText(m), "\n"))
	}
}

// Short outcomes leave the list at its usual width, not a narrow one.
func TestShortOutcomesKeepTheUsualListWidth(t *testing.T) {
	it := item("feat", true, agent("1", wire.StatusWorking, time.Minute))
	it.Outcome = "Fix it"
	settle(&it)
	m, _ := newModel(t, []wire.Task{it}) // 120 columns: the usual width is 34
	if got := m.listWidth(); got != 34 {
		t.Errorf("list width = %d, want 34", got)
	}
}

func TestTheOutcomeIsReadableAtNormalWidthWithARealisticName(t *testing.T) {
	it := item("ENG-3794-exclude", true, agent("1", wire.StatusWorking, time.Minute))
	it.Outcome = "Retire the exclusion"
	settle(&it)
	m, _ := newModel(t, []wire.Task{it}) // 120 columns
	if line := rowWith(m, "Retire the exclusion"); line == "" {
		t.Errorf("the outcome isn't shown whole at 120 columns:\n%s", strings.Join(listText(m), "\n"))
	}
}

func TestTheFallbackTitleShowsOnASecondLineToo(t *testing.T) {
	it := item("ENG-3794-exclude", true, agent("1", wire.StatusWorking, time.Minute))
	m, _ := newModel(t, []wire.Task{it})
	if rowWith(m, "title 1") == "" {
		t.Errorf("the agent's title isn't shown:\n%s", strings.Join(listText(m), "\n"))
	}
}

func TestTheSelectedTwoLineRowStaysInViewWhenScrolling(t *testing.T) {
	var items []wire.Task
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		it := item("task-"+n, true, agent(n, wire.StatusWorking, time.Minute))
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

// A sub task whose parent is running names it after its own name, on its
// title line: `C  ↳ P`. No row is indented, so names, ages and
// second lines all line up.
func TestViewNamesASubTasksParentAfterItsName(t *testing.T) {
	p := subTask("P", "", agent("p", wire.StatusWorking, time.Minute))
	c := subTask("C", "P", agent("c", wire.StatusWorking, 5*time.Minute))
	p.Outcome, c.Outcome = "parent outcome", "child outcome"
	settle(&p)
	settle(&c)
	m, _ := newModel(t, sorted([]wire.Task{p, c}))
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 30})
	lines := listText(m)
	pi, ci := -1, -1
	for i, l := range lines {
		switch {
		case strings.Contains(l, " C "):
			ci = i
		case strings.Contains(l, " P "):
			pi = i
		}
	}
	if pi < 0 || ci < 0 {
		t.Fatalf("rows missing:\n%s", strings.Join(lines, "\n"))
	}
	pl, cl := lines[pi], lines[ci]
	if !strings.Contains(cl, " C  ↳ P ") || strings.Contains(pl, "↳") {
		t.Errorf("C should name P after its name, and P name nothing:\n%s\n%s", pl, cl)
	}
	if strings.Index(cl, "C") != strings.Index(pl, "P") {
		t.Errorf("C should start in P's column:\n%s\n%s", pl, cl)
	}
	if len([]rune(pl)) != len([]rune(cl)) {
		t.Errorf("age columns out of line:\n%s\n%s", pl, cl)
	}
	if strings.Index(lines[ci+1], "child") != strings.Index(lines[pi+1], "parent") {
		t.Errorf("second lines should start in one column:\n%s\n%s", lines[pi+1], lines[ci+1])
	}
}

// The hint never moves the age. When a name and its hint are too long for
// the list, the hint is cut first, then the name, as the list cuts names. A
// hint with no room for a letter of the parent's name is left out.
func TestViewCutsTheHintBeforeTheName(t *testing.T) {
	parent := "P-" + strings.Repeat("p", 70)
	p := subTask(parent, "", agent("p", wire.StatusWorking, time.Minute))
	short := subTask("C", parent, agent("c", wire.StatusWorking, 2*time.Minute))
	full := subTask(strings.Repeat("f", 29), parent, agent("f", wire.StatusWorking, 3*time.Minute))
	long := subTask("C-"+strings.Repeat("n", 70), parent, agent("n", wire.StatusWorking, 4*time.Minute))
	long.Outcome = "child " + strings.Repeat("outcome ", 20)
	settle(&long)
	m, _ := newModel(t, sorted([]wire.Task{p, short, full, long}))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	lw := m.listWidth()
	if lw != 40 {
		t.Fatalf("listWidth = %d, want the cap, half of 80", lw)
	}
	pl := rowWith(m, "◐ P-p")
	if pl == "" {
		t.Fatalf("P's row is missing:\n%s", strings.Join(listText(m), "\n"))
	}
	for _, c := range []struct {
		find, why string
		ok        func(line string) bool
	}{
		{" C  ↳ P-p", "C's name whole, the hint cut", func(l string) bool {
			return strings.Contains(l, " C  ↳ P-pp") && strings.Contains(l, "…")
		}},
		{full.Name, "the name whole, no hint", func(l string) bool { return !strings.Contains(l, "↳") }},
		{" C-n", "the name cut, no hint", func(l string) bool { return strings.Contains(l, "…") && !strings.Contains(l, "↳") }},
	} {
		l := rowWith(m, c.find)
		if l == "" || !c.ok(l) || ansi.StringWidth(l) != ansi.StringWidth(pl) || ansi.StringWidth(l) > lw {
			t.Errorf("want %s, its age under P's, within %d:\n%s\n%s", c.why, lw, pl, l)
		}
	}
	outcome := rowWith(m, "child outcome")
	if !strings.HasPrefix(outcome, "   child") || !strings.HasSuffix(outcome, "…") || ansi.StringWidth(outcome) > lw {
		t.Errorf("the outcome should be cut within %d:\n%s", lw, outcome)
	}
}

func TestAMarkedTaskShowsWhyItsReady(t *testing.T) {
	it := item("feat", true, agent("1", wire.StatusWorking, time.Minute))
	it.Outcome = "Retire the exclusion"
	settle(&it)
	it.DoneReason, it.DoneAt = "the PR merged", now.Add(-2*time.Hour)
	m, _ := newModel(t, []wire.Task{it})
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
	m, _ := newModel(t, []wire.Task{it})
	press(m, "x")
	want := " remove feat? ready: the PR merged; its worktree and session go; the branch stays  [y/N]"
	if got := bottomLine(m); strings.TrimRight(got, " ") != want {
		t.Errorf("line = %q, want %q", got, want)
	}
}

func TestAnUnmarkedTasksConfirmationIsUnchanged(t *testing.T) {
	m, _ := newModel(t, []wire.Task{item("feat", true)})
	press(m, "x")
	want := " remove feat? its worktree and session go; the branch stays  [y/N]"
	if got := bottomLine(m); strings.TrimRight(got, " ") != want {
		t.Errorf("line = %q, want %q", got, want)
	}
}

// A marked sub task's reason sits under its name, where every row's second
// line starts, and is cut within the list.
func TestAMarkedSubTaskShowsWhyItsReadyUnderItsName(t *testing.T) {
	p := subTask("P", "", agent("p", wire.StatusWorking, time.Minute))
	c := subTask("C", "P", agent("c", wire.StatusWorking, 5*time.Minute))
	c.DoneReason, c.DoneAt = "merged "+strings.Repeat("reason ", 20), now.Add(-time.Hour)
	m, _ := newModel(t, sorted([]wire.Task{p, c}))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	lw := m.listWidth()
	lines := listText(m)
	ci := -1
	for i, l := range lines {
		if strings.Contains(l, " C  ↳ P") {
			ci = i
		}
	}
	if ci < 0 || ci+1 >= len(lines) {
		t.Fatalf("C's row, naming P, is missing:\n%s", strings.Join(lines, "\n"))
	}
	second := lines[ci+1]
	if !strings.HasPrefix(second, "   ready to remove: merged") || !strings.HasSuffix(second, "…") || ansi.StringWidth(second) > lw {
		t.Errorf("C's reason should be under its name and cut within %d:\n%s", lw, second)
	}
}

// A long reason is cut so the confirmation still ends in [y/N].
func TestConfirmingRemoveCutsALongReason(t *testing.T) {
	it := item("feat", true)
	it.DoneReason, it.DoneAt = "the PR merged "+strings.Repeat("and more ", 30), now.Add(-time.Hour)
	m, _ := newModel(t, []wire.Task{it})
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
	it.Run = wire.TaskRun{ID: "qid::run:1", DisplayID: "ab12cd34", Workflow: "remove", State: "parked",
		Activity: "trash:backend", Reason: "conflict: backend has changes", Since: now.Add(-time.Hour)}
	m, _ := newModel(t, []wire.Task{it})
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
	it.Run = wire.TaskRun{}
	m, _ = newModel(t, []wire.Task{it})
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
	it.Run = wire.TaskRun{ID: "qid::run:1", DisplayID: "ab12cd34", Workflow: "remove", State: "parked",
		Activity: "trash:backend", Reason: "conflict:\n" + strings.Repeat("backend has changes you haven't committed ", 12),
		Since: now.Add(-time.Hour)}
	m, _ := newModel(t, []wire.Task{it})
	frame := ansi.Strip(m.View())
	if !strings.Contains(frame, "(wisp workflow show ab12cd34): conflict:") {
		t.Errorf("the run row lacks its command, then the reason on one line:\n%s", frame)
	}
}

// A config.toml wispd couldn't reload shows on the list's first line, in
// doctor's words, cut to the list's width, above the filter line; the rows
// below it keep the cursor in view. A list whose config decodes removes it.
func TestAConfigErrorShowsAboveTheList(t *testing.T) {
	const want = "config.toml: line 3: bad (wispd's chores keep the previous one; commands fail until it's fixed)"
	m, _, _ := feedModel(t, Options{})
	m.Update(Feed{List: &List{Items: sample(), Config: "line 3: bad"}})
	if first := strings.TrimSpace(strings.Split(ansi.Strip(m.viewList(200, 20)), "\n")[0]); first != want {
		t.Errorf("a wide list's first line is %q, want %q", first, want)
	}
	lines := listText(m)
	if !strings.HasPrefix(strings.TrimSpace(lines[0]), "config.toml: line 3: bad") || !strings.HasSuffix(lines[0], "…") {
		t.Errorf("the list's first line is %q, want the config's error cut to the list's width", lines[0])
	}
	if w := ansi.StringWidth(lines[0]); w > m.listWidth() {
		t.Errorf("the config line is %d wide, wider than the list's %d", w, m.listWidth())
	}

	press(m, "/", "f", "i", "n", "enter")
	lines = listText(m)
	if !strings.HasPrefix(strings.TrimSpace(lines[0]), "config.toml:") || strings.TrimSpace(lines[1]) != "/ fin" {
		t.Errorf("with a filter, the list starts %q, want the config line, then the filter's", lines[:2])
	}

	press(m, "esc")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 8})
	press(m, ".", "G") // the last task, under the hidden ones
	if name := m.Selected().Name; !strings.Contains(strings.Join(listText(m), "\n"), name) {
		t.Errorf("on a short screen the selected %s is out of view:\n%s", name, strings.Join(listText(m), "\n"))
	}

	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(Feed{List: &List{Items: sample()}})
	if text := strings.Join(listText(m), "\n"); strings.Contains(text, "config.toml") {
		t.Errorf("a list whose config decodes still shows the config line:\n%s", text)
	}
}

// The detail's header shows the task's attention with its first agent's
// glyph, as wispd gives it: agents come most urgent first. A live task
// with no agent is idle, with no glyph.
func TestTheHeaderGlyphIsTheFirstAgents(t *testing.T) {
	waiting := agent("2", wire.StatusNeedsYou, 2*time.Minute)
	waiting.Reason = wire.ReasonApproval
	it := item("feat", true, agent("1", wire.StatusWorking, time.Minute), waiting)
	m, _ := newModel(t, []wire.Task{it})
	if got := lineWith(detailLines(m), "feat"); got != "feat  ! needs you" {
		t.Errorf("header = %q, want %q", got, "feat  ! needs you")
	}

	m, _ = newModel(t, []wire.Task{item("feat", true)})
	if got := lineWith(detailLines(m), "feat"); got != "feat  idle" {
		t.Errorf("header with no agent = %q, want %q", got, "feat  idle")
	}
}
