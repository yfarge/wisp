package testkit

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
)

// The golden files (exits.golden, reads.golden, picker.golden) hold one
// case per "=== " line, each normalised so it reads the same on any machine.

// MatchGolden compares the cases got with the golden file's, or, with
// update, writes the file from them.
func MatchGolden(t *testing.T, golden string, update bool, got []string) {
	t.Helper()
	if update {
		// Refuse to overwrite: a Decision's commit removes the file and
		// writes it again, so a stray -update-* can't change it.
		if _, err := os.Stat(golden); err == nil {
			t.Fatalf("%s exists: remove it first, and only in a Decision's commit; any other diff is a bug in the change", golden)
		}
		if err := os.WriteFile(golden, []byte(strings.Join(got, "")), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	data, err := os.ReadFile(golden)
	if errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s: no such file", golden)
	}
	if err != nil {
		t.Fatal(err)
	}
	want := SplitExitCases(string(data))
	for i := range max(len(got), len(want)) {
		var g, w string
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if g != w {
			t.Fatalf("case %d differs from %s (want %d cases, got %d):\n%s",
				i+1, golden, len(want), len(got), UnifiedDiff(golden, w, g))
		}
	}
}

// CaseText renders one case as the golden files hold it: its name, the
// command, the exit code, then stdout and stderr, normalised.
func (s *Sandbox) CaseText(name, command string, code int, stdout, stderr string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "=== %s\n", name)
	b.WriteString(command)
	fmt.Fprintf(&b, "\nexit %d\n", code)
	for _, stream := range []struct{ name, text string }{{"stdout", stdout}, {"stderr", stderr}} {
		fmt.Fprintf(&b, "--- %s\n", stream.name)
		text := s.Normalise(stream.text)
		b.WriteString(text)
		// The file marks a stream with no trailing newline, so one that
		// ends in "\n" can be told from one that doesn't.
		if text != "" && !strings.HasSuffix(text, "\n") {
			b.WriteString("\n(no trailing newline)\n")
		}
	}
	return b.String()
}

// Normalise replaces what differs between runs and machines: the
// sandbox's home (as /private/tmp/… and /tmp/… on macOS) becomes $HOME,
// the binary's path $WISP, the tmux socket's name $SOCK, and this test's
// pid, as a run's owner, $PID, and the setup run a case's prep named
// (setupRun) <display id>. Longest first, so one never eats part of
// another.
func (s *Sandbox) Normalise(text string) string {
	pairs := [][2]string{
		{s.Home, "$HOME"},
		{strings.TrimPrefix(s.Home, "/private"), "$HOME"},
		{s.Bin, "$WISP"},
		{strings.TrimPrefix(s.Bin, "/private"), "$WISP"},
		{s.Sock, "$SOCK"},
		// A run this test owns names it: conflict: a busy task.
		{fmt.Sprintf("(pid %d)", os.Getpid()), "(pid $PID)"},
	}
	if s.SetupRunDisplay != "" {
		pairs = append(pairs, [2]string{s.SetupRunDisplay, "<display id>"})
	}
	slices.SortStableFunc(pairs, func(a, b [2]string) int { return len(b[0]) - len(a[0]) })
	for _, p := range pairs {
		text = strings.ReplaceAll(text, p[0], p[1])
	}
	return text
}

// SplitExitCases splits the golden file into its cases, each starting at
// its "=== " line.
func SplitExitCases(data string) []string {
	var cases []string
	for _, line := range strings.SplitAfter(data, "\n") {
		if strings.HasPrefix(line, "=== ") || len(cases) == 0 {
			cases = append(cases, "")
		}
		cases[len(cases)-1] += line
	}
	if len(cases) == 1 && cases[0] == "" {
		return nil
	}
	return cases
}

// UnifiedDiff is a line diff of want, from the golden file named file, and
// got: "-" for a line only in want, "+" for one only in got, " " for one in
// both.
func UnifiedDiff(file, want, got string) string {
	a, b := strings.SplitAfter(want, "\n"), strings.SplitAfter(got, "\n")
	// lcs[i][j] is the length of the longest common run of a[i:] and b[j:].
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out strings.Builder
	out.WriteString("--- " + file + "\n+++ this build\n")
	line := func(mark, text string) {
		if text == "" {
			return // the empty piece after a final newline
		}
		out.WriteString(mark + strings.TrimSuffix(text, "\n"))
		if !strings.HasSuffix(text, "\n") {
			out.WriteString(" (no trailing newline)")
		}
		out.WriteString("\n")
	}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			line(" ", a[i])
			i, j = i+1, j+1
		case lcs[i+1][j] >= lcs[i][j+1]:
			line("-", a[i])
			i++
		default:
			line("+", b[j])
			j++
		}
	}
	for ; i < len(a); i++ {
		line("-", a[i])
	}
	for ; j < len(b); j++ {
		line("+", b[j])
	}
	return out.String()
}
