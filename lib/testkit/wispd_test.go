package testkit

import "testing"

// A wispd a test starts finds a failing claude first on its PATH, writes
// its notes to a log, and runs no chore on a timer: no test reaches a real
// Claude or the desktop. The checker itself refuses an environment that
// has none of the three.
func TestATestsWispdReachesNeitherClaudeNorTheDesktop(t *testing.T) {
	if p := daemonEnvProblems(WispdEnv(t.TempDir(), t.TempDir())); len(p) > 0 {
		t.Errorf("WispdEnv: %q", p)
	}
	s := NewSandbox(t, "").WithoutDaemon()
	if p := daemonEnvProblems(s.DaemonEnv()); len(p) > 0 {
		t.Errorf("the sandbox's wispd: %q", p)
	}
	if p := daemonEnvProblems([]string{"PATH=" + t.TempDir()}); len(p) != 3 {
		t.Errorf("an environment with none of the three: problems %q, want 3", p)
	}
}
