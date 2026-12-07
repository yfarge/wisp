package command

import (
	"bytes"
	"strings"
	"testing"
)

func TestListMarksStateAndHidesArchived(t *testing.T) {
	entries := []listEntry{
		{Name: "live", Repo: "r", Branch: "live", TmuxActive: true},
		{Name: "quiet", Repo: "r", Branch: "quiet"},
		{Name: "old", Repo: "r", Branch: "old", Dormant: true},
		{Name: "away", Repo: "r", Branch: "away", Archived: true},
	}
	var out bytes.Buffer
	printTable(&out, visible(entries, false))
	got := out.String()
	for _, want := range []string{"live", "active", "quiet", "no session", "old", "☾ dormant"} {
		if !strings.Contains(got, want) {
			t.Errorf("table lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "away") {
		t.Errorf("an archived workspace shows by default:\n%s", got)
	}
	out.Reset()
	printTable(&out, visible(entries, true))
	if !strings.Contains(out.String(), "archived") {
		t.Errorf("--all hides the archived one:\n%s", out.String())
	}
}
