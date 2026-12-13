package add

import "testing"

func TestBriefOutcome(t *testing.T) {
	for in, want := range map[string]string{
		"# Title\nbody": "Title", "\n  \n### A  b\n": "A b", "plain": "plain", "": "", "#\n#  \nx": "x",
	} {
		if got := BriefOutcome(in); got != want {
			t.Errorf("BriefOutcome(%q) = %q, want %q", in, got, want)
		}
	}
}
