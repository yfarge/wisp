//go:build wisptest

package wispd

import "testing"

// In a test build WISP_TEST_RESUME=manual sets ManualResume, so a sandbox
// test's wispd leaves the interrupted runs its fixture stored.
func TestATestBuildLeavesUnfinishedRunsWhenTheTestSays(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, c := range []struct {
		env  string
		want bool
	}{{"manual", true}, {"", false}, {"auto", false}} {
		t.Setenv("WISP_TEST_RESUME", c.env)
		opts, err := DefaultOptions()
		if err != nil {
			t.Fatal(err)
		}
		if opts.ManualResume != c.want {
			t.Errorf("WISP_TEST_RESUME=%q: ManualResume = %v, want %v", c.env, opts.ManualResume, c.want)
		}
	}
}
