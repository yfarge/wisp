package command

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/testkit"
)

// copyWisp copies the test build to dst, as a new file: a new inode and
// mtime, as an install's rename puts in place.
func copyWisp(t *testing.T, dst string) {
	t.Helper()
	src, err := os.Open(testkit.Wisp(t))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, src); err != nil {
		out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		t.Fatal(err)
	}
}

// An upgrade mid-run: wispd, run from its own copy of wisp, sees the copy
// replaced while a remove is paused after stop. It lets stop end, releases
// the run and exits to restart (75). The next wispd, which launchd starts
// once the command kicks it, resumes the run from the next activity, so
// stop and teardown run once, and the command, watching across the
// restart, ends as the run does. The copy is this build again: a real
// upgrade's command meets a wispd of another build, and stops watching
// with "the run goes on: wisp workflow show <id>" (the F21 check).
func TestAnUpgradeMidRunFinishesInTheNextWispd(t *testing.T) {
	s := tornDownSandbox(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "wisp")
	copyWisp(t, exe)
	s.StopWispd()
	s.Wispd = testkit.LaunchDaemonFrom(t, exe, append(s.DaemonEnv(), "WISP_TEST_WATCH_EVERY=100ms"))
	testkit.WaitHealthy(t, s.Socket())
	old := s.Wispd

	w := s.start([]string{pauseRemove("stop")}, "remove", "X")
	pause := s.waitForPause()
	kicked := s.Launchctl.Kicked() // the command's kick is one after this
	copyWisp(t, exe)               // the upgrade
	// The pause goes once the old wispd has seen the upgrade, and waits
	// for stop to end to release the run.
	s.WaitFor("the old wispd to see the upgrade", func() bool {
		return strings.Contains(old.Log(), "wispd restarting: wisp's executable "+exe+" changed")
	})
	os.Remove(pause)
	if code := old.ExitCode(t); code != 75 {
		t.Errorf("the old wispd exited %d, want 75 (restart)", code)
	}
	if got := s.query("SELECT state, owner_pid IS NULL FROM workflow_run WHERE workflow = 'remove'"); got != "running|1" {
		t.Errorf("the released run is %q, want running with no owner", got)
	}
	s.WaitFor("the command to kick launchd", func() bool { return s.Launchctl.Kicked() > kicked })
	s.RestartWispd() // what launchd does

	out, code := w.wait()
	if code != 0 || strings.Contains(out, "stopped watching") {
		t.Errorf("exit %d, want 0, having watched the run to its end:\n%s", code, out)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'remove'"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
	s.gone("X")
	if got := s.query("SELECT attempts FROM workflow_activity WHERE name = 'stop'"); got != "1" {
		t.Errorf("stop ran %s times, want once", got)
	}
	if got := s.query("SELECT count(*) FROM event WHERE type = 'task_removed'"); got != "1" {
		t.Errorf("%s task_removed events, want 1", got)
	}
	if b, _ := os.ReadFile(s.Path("torn-down")); string(b) != "x\n" {
		t.Errorf("teardown ran %d times, want once", strings.Count(string(b), "x"))
	}
}
