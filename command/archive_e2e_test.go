package command

import (
	"os"
	"strings"
	"syscall"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/snapshot"
)

// pauseArchive is the failpoint that pauses wisp archive's run after this
// step.
func pauseArchive(step string) string { return "WISP_FAIL_ACTIVITY=archive/" + step + "=pause" }

// archivedWhole checks that every worktree of the task called name is
// archived (want) or none is.
func (s *sandbox) archivedWhole(name string, want bool) {
	s.t.Helper()
	got := s.archivedByRepo(name)
	if len(got) == 0 {
		s.t.Fatalf("%s has no worktrees", name)
	}
	for repo, archived := range got {
		if archived != want {
			s.t.Errorf("%s/%s archived %v, want %v", name, repo, archived, want)
		}
	}
}

// hasSnapshot reports whether the task with this id has a snapshot.
func (s *sandbox) hasSnapshot(id string) bool {
	s.t.Helper()
	st := s.store()
	defer st.Close()
	snap, err := snapshot.Get(st, qid.Qid(id))
	if err != nil {
		s.t.Fatal(err)
	}
	return snap != nil
}

// wisp archive runs as a workflow: it archives the task, snapshots its
// session and stops it, says so as it always has, and the run completes.
func TestArchivingATaskCompletesItsRun(t *testing.T) {
	s := taskSandbox(t, "")
	id := s.taskIDOf("ENG-1")

	stdout, stderr, code := s.wispSplit("wisp archive", s.home, nil, "", "archive", "ENG-1")
	if want := "wisp: archived ENG-1; wisp resume ENG-1 brings it back\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit %d, stdout %q, stderr %q; want 0, %q, nothing", code, stdout, stderr, want)
	}
	s.archivedWhole("ENG-1", true)
	if s.hasSession("ENG-1") {
		t.Error("ENG-1's session still runs")
	}
	if !s.hasSnapshot(id) {
		t.Error("ENG-1 has no snapshot")
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
	if got := s.query("SELECT count(*) FROM event WHERE type = 'task_archived' AND json_extract(source, '$.run_id') = (SELECT id FROM workflow_run WHERE workflow = 'archive')"); got != "1" {
		t.Errorf("%s task_archived events name the run, want 1", got)
	}

	if out, err := s.wisp(s.home, "resume", "ENG-1", "--no-attach"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	s.runsTagged("ENG-1", id, "backend:terminal", "frontend:terminal")
	s.archivedWhole("ENG-1", false)
}

// A session of the task's name with no tag, as sessions made before they
// were tagged have, is tagged with the task's id first, as wisp migrate
// does: wisp archive stops it, as it always has.
func TestArchiveStopsAnUntaggedSessionOfItsName(t *testing.T) {
	s := taskSandbox(t, "")
	s.tmux("set-option", "-u", "-t", "=ENG-1:", "@ws_session")

	if out, err := s.wisp(s.home, "archive", "ENG-1"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	if s.hasSession("ENG-1") {
		t.Error("ENG-1's session still runs")
	}
	s.archivedWhole("ENG-1", true)
}

// Ctrl-C before the stop, the archive's pivot, undoes it: the task isn't
// archived, and its session runs on.
func TestCtrlCBeforeTheStopUnarchives(t *testing.T) {
	s := taskSandbox(t, "")
	id := s.taskIDOf("ENG-1")
	w := s.start([]string{pauseArchive("snapshot")}, "archive", "ENG-1")
	pause := s.waitForPause()
	s.archivedWhole("ENG-1", true)
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling: finishing snapshot, then undoing")
	os.Remove(pause)
	out, code := w.wait()
	if code != 1 || !strings.HasSuffix(out, "wisp: cancelled: archive of ENG-1 undone\n") || strings.Contains(out, "wisp: archived") {
		t.Errorf("exit %d, want 1 ending with the cancelled line, and no archived line:\n%s", code, out)
	}
	s.archivedWhole("ENG-1", false)
	s.runsTagged("ENG-1", id, "backend:terminal", "frontend:terminal")
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'"); got != "cancelled" {
		t.Errorf("the run is %q, want cancelled", got)
	}
}

// wisp archive from inside the session it stops switches the terminal
// away, then hands its run off to a detached _run, and says so (Decision
// 27) before the session goes. The run is paused after its snapshot, so
// the line can be read first.
func TestArchiveFromInsideItsSessionHandsOff(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	id := s.taskIDOf("feat")
	s.attach("feat")
	t.Cleanup(s.removePauses) // a failure below leaves the detached run paused
	out := s.path("archive.out")

	s.typeIn(s.pane("feat", "backend:terminal"),
		"env "+pauseArchive("snapshot")+" "+s.bin+" archive >"+out+".tmp 2>&1; mv "+out+".tmp "+out)

	s.waitFor("the archive's output", func() bool { return exists(out) })
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want := "wisp: archiving feat in the background; wisp resume feat brings it back (log: " + s.path("state/wisp/logs/runs.log") + ")\n"
	if string(b) != want {
		t.Fatalf("wisp archive said:\n%s\nwant:\n%s", b, want)
	}
	pause := s.waitForPause()
	if got := s.tmux("list-clients", "-F", "#{client_session}"); got != "keep" {
		t.Errorf("the client is on %q, want keep: wisp archive switches it away first", got)
	}
	os.Remove(pause)
	s.waitFor("feat's session to stop", func() bool { return !s.hasSession("feat") })
	s.waitForDetached()
	s.archivedWhole("feat", true)
	if !s.hasSnapshot(id) {
		t.Error("feat has no snapshot")
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
}

// archiveCutShort leaves ENG-1's archive run interrupted after its
// snapshot, as a closed terminal would: the task is archived, its session
// still runs, and the run has no owner. It gives the run's display id.
func archiveCutShort(t *testing.T, s *sandbox) string {
	t.Helper()
	w := s.start([]string{pauseArchive("snapshot")}, "archive", "ENG-1")
	pause := s.waitForPause()
	w.signal(syscall.SIGHUP)
	os.Remove(pause)
	if out, code := w.wait(); code == 0 {
		t.Fatalf("the hung-up archive exited 0:\n%s", out)
	}
	if got := s.query("SELECT state, owner_pid IS NULL FROM workflow_run WHERE workflow = 'archive'"); got != "running|1" {
		t.Fatalf("the run is %q, want running with no owner", got)
	}
	return s.query("SELECT display_id FROM workflow_run WHERE workflow = 'archive'")
}

// An archive meeting an archive of the task cut short finishes that one
// and starts no second run: nothing is left to do.
func TestArchiveFinishesAnArchiveCutShortAndStartsNoOther(t *testing.T) {
	s := taskSandbox(t, "")
	id := archiveCutShort(t, s)

	stdout, stderr, code := s.wispSplit("the next archive", s.home, nil, "", "archive", "ENG-1")
	if code != 0 {
		t.Fatalf("the next archive exited %d:\n%s", code, stderr)
	}
	if want := "wisp: finishing the archive of ENG-1 that was cut short (run " + id + ")\n"; !strings.HasPrefix(stderr, want) {
		t.Errorf("the next archive said:\n%s\nwant it to start %q", stderr, want)
	}
	if want := "wisp: archived ENG-1; wisp resume ENG-1 brings it back\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
	if got := s.query("SELECT group_concat(state) FROM workflow_run WHERE workflow = 'archive'"); got != "completed" {
		t.Errorf("the archive runs are %q, want one, completed", got)
	}
	s.archivedWhole("ENG-1", true)
	if s.hasSession("ENG-1") {
		t.Error("ENG-1's session still runs")
	}
}

// wisp resume meets a run on the task first (Decision 29): an archive cut
// short is finished, then the task is resumed.
func TestResumeFinishesAnArchiveCutShortFirst(t *testing.T) {
	s := taskSandbox(t, "")
	tid := s.taskIDOf("ENG-1")
	id := archiveCutShort(t, s)

	_, stderr, code := s.wispSplit("wisp resume", s.home, nil, "", "resume", "ENG-1", "--no-attach")
	if code != 0 {
		t.Fatalf("wisp resume exited %d:\n%s", code, stderr)
	}
	if want := "wisp: finishing the archive of ENG-1 that was cut short (run " + id + ")\n"; !strings.HasPrefix(stderr, want) {
		t.Errorf("wisp resume said:\n%s\nwant it to start %q", stderr, want)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'"); got != "completed" {
		t.Errorf("the archive run is %q, want completed", got)
	}
	s.archivedWhole("ENG-1", false)
	s.runsTagged("ENG-1", tid, "backend:terminal", "frontend:terminal")
}

// wisp resume of a task whose archive parked is refused, naming the run,
// and changes nothing: the archive's stop would otherwise stop the
// session it brings back.
func TestResumeDuringAParkedArchiveIsRefused(t *testing.T) {
	s := taskSandbox(t, "")
	w := s.start([]string{pauseArchive("snapshot")}, "archive", "ENG-1")
	pause := s.waitForPause()
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling: finishing snapshot, then undoing")
	w.signal(os.Interrupt)
	w.waitForLine("wisp: stopping after snapshot")
	os.Remove(pause)
	if out, code := w.wait(); code != 1 {
		t.Fatalf("the parked archive exited %d, want 1:\n%s", code, out)
	}
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'archive'")
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'"); got != "parked" {
		t.Fatalf("the run is %q, want parked", got)
	}

	_, stderr, code := s.wispSplit("wisp resume", s.home, nil, "", "resume", "ENG-1", "--no-attach")
	if want := "wisp: ENG-1 has a parked archive run: wisp workflow show " + id + "\n"; code == 0 || stderr != want {
		t.Errorf("exit %d, said:\n%s\nwant a failure saying %q", code, stderr, want)
	}
	s.archivedWhole("ENG-1", true)
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'"); got != "parked" {
		t.Errorf("the run is %q, want parked still", got)
	}
}

// wisp resume --all skips a task a parked run holds, saying why, and
// restores the others (Decision 29).
func TestResumeAllSkipsATaskARunHolds(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	for _, name := range []string{"a", "b"} {
		if out, err := s.wisp(s.path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add: %v\n%s", err, out)
		}
	}
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	for _, name := range []string{"a", "b"} {
		s.tmux("kill-session", "-t", "="+name)
		// Running when an earlier tmux server died; none runs now.
		st := s.store()
		snap, err := snapshot.Get(st, qid.Qid(s.taskIDOf(name)))
		if err == nil && snap != nil {
			snap.Server = "100"
			_, err = snapshot.Save(st, qid.Qid(s.taskIDOf(name)), *snap)
		}
		st.Close()
		if err != nil || snap == nil {
			t.Fatalf("%s's snapshot: %v, %v", name, snap, err)
		}
	}
	id := s.addRunOn(1, "a", "parked", run.Owner{})

	out, err := s.wisp(s.home, "resume", "--all", "--no-attach")
	if err != nil {
		t.Fatalf("wisp resume --all: %v\n%s", err, out)
	}
	if want := "skipped: a has a parked add run: wisp workflow show " + id; !strings.Contains(out, want) {
		t.Errorf("wisp resume --all said:\n%s\nwant it to skip %q", out, want)
	}
	if s.hasSession("a") {
		t.Error("a was restored")
	}
	if !s.hasSession("b") {
		t.Error("b wasn't restored")
	}
}
