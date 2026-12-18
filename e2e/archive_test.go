package e2e

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
)

// pauseArchive is the failpoint that pauses wisp archive's run after this
// step.
func pauseArchive(step string) string { return "WISP_FAIL_ACTIVITY=archive/" + step + "=pause" }

// archivedWhole checks that every worktree of the task called name is
// archived (want) or none is.
func (s *sandbox) archivedWhole(name string, want bool) {
	s.T.Helper()
	got := s.archivedByRepo(name)
	if len(got) == 0 {
		s.T.Fatalf("%s has no worktrees", name)
	}
	for repo, archived := range got {
		if archived != want {
			s.T.Errorf("%s/%s archived %v, want %v", name, repo, archived, want)
		}
	}
}

// hasSnapshot reports whether the task with this id has a snapshot.
func (s *sandbox) hasSnapshot(id string) bool {
	s.T.Helper()
	st := s.store()
	defer st.Close()
	snap, err := snapshot.Get(st, qid.Qid(id))
	if err != nil {
		s.T.Fatal(err)
	}
	return snap != nil
}

// wisp archive runs as a workflow: it archives the task, snapshots its
// session and stops it, says so as it always has, and the run completes.
func TestArchivingATaskCompletesItsRun(t *testing.T) {
	s := taskSandbox(t, "")
	id := s.taskIDOf("cache-tab")

	stdout, stderr, code := s.WispSplit("wisp archive", s.Home, nil, "", "archive", "cache-tab")
	if want := "wisp: archived cache-tab; wisp resume cache-tab brings it back\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit %d, stdout %q, stderr %q; want 0, %q, nothing", code, stdout, stderr, want)
	}
	s.archivedWhole("cache-tab", true)
	if s.HasSession("cache-tab") {
		t.Error("cache-tab's session still runs")
	}
	if !s.hasSnapshot(id) {
		t.Error("cache-tab has no snapshot")
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
	if got := s.query("SELECT count(*) FROM event WHERE type = 'task_archived' AND json_extract(source, '$.run_id') = (SELECT id FROM workflow_run WHERE workflow = 'archive')"); got != "1" {
		t.Errorf("%s task_archived events name the run, want 1", got)
	}

	if out, err := s.Wisp(s.Home, "resume", "cache-tab", "--no-attach"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	s.runsTagged("cache-tab", id, "backend:terminal", "frontend:terminal")
	s.archivedWhole("cache-tab", false)
}

// A session of the task's name with no tag, as sessions made before they
// were tagged have, is tagged with the task's id first, as wisp migrate
// does: wisp archive stops it, as it always has.
func TestArchiveStopsAnUntaggedSessionOfItsName(t *testing.T) {
	s := taskSandbox(t, "")
	s.Tmux("set-option", "-u", "-t", "=cache-tab:", "@ws_session")

	if out, err := s.Wisp(s.Home, "archive", "cache-tab"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	if s.HasSession("cache-tab") {
		t.Error("cache-tab's session still runs")
	}
	s.archivedWhole("cache-tab", true)
}

// Ctrl-C before the stop, the archive's pivot, undoes it: the task isn't
// archived, and its session runs on.
func TestCtrlCBeforeTheStopUnarchives(t *testing.T) {
	s := taskSandbox(t, "")
	id := s.taskIDOf("cache-tab")
	w := s.start([]string{pauseArchive("snapshot")}, "archive", "cache-tab")
	pause := s.waitForPause()
	s.archivedWhole("cache-tab", true)
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling: finishing snapshot, then undoing")
	os.Remove(pause)
	out, code := w.wait()
	if code != 1 || !strings.HasSuffix(out, "wisp: cancelled: archive of cache-tab undone\n") || strings.Contains(out, "wisp: archived") {
		t.Errorf("exit %d, want 1 ending with the cancelled line, and no archived line:\n%s", code, out)
	}
	s.archivedWhole("cache-tab", false)
	s.runsTagged("cache-tab", id, "backend:terminal", "frontend:terminal")
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'"); got != "cancelled" {
		t.Errorf("the run is %q, want cancelled", got)
	}
}

// wisp archive from inside the session it stops says that it goes on in
// wispd, and leaves the run to wispd (F8). The run's stop switches the
// terminal to another session, and only then stops the session: the run
// is paused after its snapshot, when the terminal is still on feat, so
// the line can be read first.
func TestArchiveFromInsideItsSessionSwitchesAwayFirst(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	id := s.taskIDOf("feat")
	s.Attach("feat")
	t.Cleanup(s.removePauses) // a failure below leaves the run paused
	out, errOut := s.Path("archive.out"), s.Path("archive.err")

	s.TypeIn(s.Pane("feat", "backend:terminal"),
		"env WISP_FORBID_STORE=1 "+pauseArchive("snapshot")+" "+s.Bin+" archive >"+out+".tmp 2>"+errOut+"; mv "+out+".tmp "+out)

	pause := s.waitForPause()
	s.WaitFor("the archive's output", func() bool { return testkit.Exists(out) })
	run := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'archive'")
	if b, _ := os.ReadFile(out); len(b) != 0 {
		t.Errorf("wisp archive said on stdout:\n%s\nwant nothing", b)
	}
	if b, _ := os.ReadFile(errOut); string(b) != "wisp: archive goes on in wispd: wisp workflow show "+run+"\n" {
		t.Errorf("wisp archive said on stderr:\n%s\nwant the line saying it goes on in wispd", b)
	}
	if got := s.Tmux("list-clients", "-F", "#{client_session}"); got != "feat" {
		t.Errorf("the terminal is on %q before the stop, want feat: it moves only once the checks pass", got)
	}
	os.Remove(pause)
	s.WaitFor("the run to complete", func() bool {
		return s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'") == "completed"
	})
	if s.HasSession("feat") {
		t.Error("feat's session still runs")
	}
	if got := s.Tmux("list-clients", "-F", "#{client_session}"); got != "keep" {
		t.Errorf("the terminal is on %q, want it switched to keep", got)
	}
	s.archivedWhole("feat", true)
	if !s.hasSnapshot(id) {
		t.Error("feat has no snapshot")
	}
}

// A terminal closed mid-archive only stops the command watching: the run
// goes on in wispd, and completes.
func TestAHungUpArchiveGoesOnInWispd(t *testing.T) {
	s := taskSandbox(t, "")
	w := s.start([]string{pauseArchive("snapshot")}, "archive", "cache-tab")
	pause := s.waitForPause()
	w.signal(syscall.SIGHUP)
	if out, code := w.wait(); code == 0 {
		t.Errorf("the hung-up archive exited 0:\n%s", out)
	}
	os.Remove(pause)
	s.WaitFor("the run to complete", func() bool {
		return s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'") == "completed"
	})
	s.archivedWhole("cache-tab", true)
	if s.HasSession("cache-tab") {
		t.Error("cache-tab's session still runs")
	}
}

// An archive cut short when wispd dies is finished by the next wispd, not
// by the next command: wisp archive, watching, ends as it completes, and
// wisp resume then brings the task back, finishing nothing first.
func TestAnArchiveCutShortIsFinishedByTheNextWispd(t *testing.T) {
	s := taskSandbox(t, "")
	tid := s.taskIDOf("cache-tab")
	s.StartWispd()
	old := s.Wispd
	w := s.start([]string{"WISP_FAIL_ACTIVITY=archive/snapshot=die"}, "archive", "cache-tab")
	if code := old.ExitCode(t); code != -1 {
		t.Fatalf("wispd exited %d, want -1: killed at cache-tab's snapshot", code)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'"); got != "running" {
		t.Fatalf("the archive is %q, want running: cut short", got)
	}
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'archive'")
	s.RestartWispd() // what launchd does
	if out, code := w.wait(); code != 0 {
		t.Fatalf("wisp archive exited %d once the next wispd finished its run:\n%s", code, out)
	}
	if want := "wispd: resuming " + id + " (archive of cache-tab)"; !strings.Contains(s.Wispd.Log(), want) {
		t.Errorf("wispd's log doesn't say %q:\n%s", want, s.Wispd.Log())
	}
	s.archivedWhole("cache-tab", true)

	_, stderr, code := s.WispSplit("wisp resume", s.Home, nil, "", "resume", "cache-tab", "--no-attach")
	if code != 0 || strings.Contains(stderr, "cut short") {
		t.Fatalf("wisp resume exited %d, want 0 finishing nothing:\n%s", code, stderr)
	}
	s.archivedWhole("cache-tab", false)
	s.runsTagged("cache-tab", tid, "backend:terminal", "frontend:terminal")
}

// wisp resume of a task whose archive parked is refused, naming the run,
// and changes nothing: the archive's stop would otherwise stop the
// session it brings back.
func TestResumeDuringAParkedArchiveIsRefused(t *testing.T) {
	s := taskSandbox(t, "")
	id := s.parkedArchiveOf("cache-tab")

	_, stderr, code := s.WispSplit("wisp resume", s.Home, nil, "", "resume", "cache-tab", "--no-attach")
	if want := "wisp: cache-tab has a parked archive run: wisp workflow show " + id + "\n"; code == 0 || stderr != want {
		t.Errorf("exit %d, said:\n%s\nwant a failure saying %q", code, stderr, want)
	}
	s.archivedWhole("cache-tab", true)
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'"); got != "parked" {
		t.Errorf("the run is %q, want parked still", got)
	}
}

// parkedArchiveOf records an archive of the task name parked at its stop,
// with its lock, as one whose stop couldn't tell would leave it: the task
// archived, its snapshot taken. It gives the run's display id.
func (s *sandbox) parkedArchiveOf(name string) string {
	s.T.Helper()
	const id = "qid::run:01937000-0000-7000-8000-0000000000a1"
	at := sqlite.Stamp(time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC))
	s.SQL(`INSERT INTO workflow_run (id, display_id, workflow, version, task_id, task, caller, input, state, reason, parked_seq,
			epoch, started_at, updated_at)
		VALUES (?, ?, 'archive', 1, (SELECT id FROM task WHERE name = ?), ?, '{"kind":"user"}',
			json_object('task_id', (SELECT id FROM task WHERE name = ?), 'task', ?, 'session', ?), 'parked', 'unknown: tmux failed', 3, 1, ?, ?)`,
		id, qid.Qid(id).DisplayID(), name, name, name, name, name, at, at)
	for i, step := range []string{"archive", "snapshot", "stop"} {
		state, kind := map[int]string{0: "done", 1: "done", 2: "pending"}[i], map[int]string{0: "local", 1: "unchecked", 2: "checked"}[i]
		s.SQL(`INSERT INTO workflow_activity (run_id, seq, name, kind, state, attempts) VALUES (?, ?, ?, ?, ?, ?)`,
			id, i+1, step, kind, state, 1)
	}
	s.SQL(`INSERT INTO workflow_lock (key, run_id) VALUES ((SELECT id FROM task WHERE name = ?), ?)`, name, id)
	s.SQL(`UPDATE worktree SET archived = 1 WHERE id IN (SELECT worktree_id FROM task_member WHERE task_id = (SELECT id FROM task WHERE name = ?))`, name)
	return qid.Qid(id).DisplayID()
}

// wisp resume --all skips a task a parked run holds, saying why, and
// restores the others (Decision 29).
func TestResumeAllSkipsATaskARunHolds(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	for _, name := range []string{"a", "b"} {
		if out, err := s.Wisp(s.Path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add: %v\n%s", err, out)
		}
	}
	// The snapshots wisp snapshot asks for, taken now.
	s.chore("snapshot")
	for _, name := range []string{"a", "b"} {
		s.Tmux("kill-session", "-t", "="+name)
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

	out, err := s.Wisp(s.Home, "resume", "--all", "--no-attach")
	if err != nil {
		t.Fatalf("wisp resume --all: %v\n%s", err, out)
	}
	if want := "skipped: a has a parked add run: wisp workflow show " + id; !strings.Contains(out, want) {
		t.Errorf("wisp resume --all said:\n%s\nwant it to skip %q", out, want)
	}
	if s.HasSession("a") {
		t.Error("a was restored")
	}
	if !s.HasSession("b") {
		t.Error("b wasn't restored")
	}
}
