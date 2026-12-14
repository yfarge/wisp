package shellquote

import "testing"

// A word is single-quoted whole, and each single quote in it is closed,
// escaped and opened again. command's TestShellQuoteSurvivesTheShell runs
// the quoted words through sh.
func TestQuote(t *testing.T) {
	for s, want := range map[string]string{
		"plain":      `'plain'`,
		"with space": `'with space'`,
		"it's":       `'it'\''s'`,
		`a"b$c`:      `'a"b$c'`,
		"":           `''`,
	} {
		if got := Quote(s); got != want {
			t.Errorf("Quote(%q) = %s, want %s", s, got, want)
		}
	}
}
