package pick

import (
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"testing"
	"time"

	"wisp/status"
)

func rowWith(m *Model, text string) string {
	for _, l := range listText(m) {
		if strings.Contains(l, text) {
			return l
		}
	}
	return ""
}

func TestPickerRowShowsTheOutcomeAfterTheName(t *testing.T) {
	it := item("feat", true, agent("1", status.Working, time.Minute))
	it.About = "Retire the exclusion"
	m, _ := newModel(t, []*Item{it}, nil)
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 30}) // a list wide enough for the whole line
	line := rowWith(m, "feat")
	if !strings.Contains(line, "Retire the exclusion") || strings.Index(line, "feat") > strings.Index(line, "Retire") {
		t.Errorf("row = %q, want the name then the outcome", line)
	}
}

func TestPickerRowFallsBackToTheAgentTitleDimmed(t *testing.T) {
	it := item("feat", true, agent("1", status.Working, time.Minute))
	if text, dimmed := aboutOrFallback(it); text != "title 1" || !dimmed {
		t.Errorf("fallback = %q, %v, want the first agent's title, dimmed", text, dimmed)
	}
	it.About = "Mine"
	if text, dimmed := aboutOrFallback(it); text != "Mine" || dimmed {
		t.Errorf("with an outcome: %q, %v", text, dimmed)
	}
	m, _ := newModel(t, []*Item{item("feat", true, agent("1", status.Working, time.Minute))}, nil)
	if line := rowWith(m, "feat"); !strings.Contains(line, "title 1") {
		t.Errorf("row = %q, want the agent's title", line)
	}
}

func TestPickerSearchMatchesTheOutcome(t *testing.T) {
	a := item("feat", true)
	a.About = "Retire the exclusion"
	b := item("other", true)
	m, _ := newModel(t, []*Item{a, b}, nil)
	press(m, "/")
	typed(m, "exclusion")
	if rowWith(m, "feat") == "" || rowWith(m, "other") != "" {
		t.Errorf("filter by outcome:\n%s", strings.Join(listText(m), "\n"))
	}
}

func TestALongOutcomeIsTruncatedToTheRow(t *testing.T) {
	it := item("feat", true, agent("1", status.Working, time.Minute))
	it.About = strings.Repeat("long ", 40)
	m, _ := newModel(t, []*Item{it}, nil)
	lines := listText(m)
	for _, l := range lines[:len(lines)-1] { // not the bottom line
		if len([]rune(l)) > 46 {
			t.Errorf("row %q is wider than the list", l)
		}
	}
}
