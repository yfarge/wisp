package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	domainconv "wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-orchestration/restore"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
)

func TestResumeAllRestoresOnlyWhatTheLastCrashLost(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	s.repo("backend")
	for _, name := range []string{"a", "b", "c"} {
		if out, err := s.wisp(s.path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add: %v\n%s", err, out)
		}
		s.tmux("kill-session", "-t", "="+name)
	}
	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// The Mac restarted with a, b and c; you resumed only a, then it
	// restarted again.
	for name, server := range map[string]string{"a": "200", "b": "100", "c": "100"} {
		w, err := task.ResolveWorktree(st, "backend/"+name, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := snapshot.Save(st, w.TaskID.Qid(), snapshot.Snapshot{Server: server, Windows: []snapshot.Window{{Name: "backend:terminal"}}}); err != nil {
			t.Fatal(err)
		}
	}

	snaps, ws, _ := restore.Restorable(st)
	var got []string
	for id := range snaps {
		got = append(got, ws[string(id)][0].Name)
	}
	if len(got) != 1 || got[0] != "a" {
		t.Errorf("Restorable = %v, want only a", got)
	}
}

// resume --all skips an archived task: one whose every worktree is
// archived. A task with one worktree archived and one not isn't.
func TestResumeAllSkipsOnlyArchivedTasks(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	s.repo("backend")
	s.repo("frontend")
	for _, name := range []string{"part", "whole"} {
		if out, err := s.wisp(s.path("src/backend"), "add", name, "--repos", "backend,frontend", "--no-attach"); err != nil {
			t.Fatalf("wisp add: %v\n%s", err, out)
		}
		s.tmux("kill-session", "-t", "="+name)
	}
	archive := `UPDATE worktree SET archived = 1 WHERE id = (SELECT m.worktree_id FROM task_member m
		JOIN task t ON t.id = m.task_id JOIN worktree w ON w.id = m.worktree_id WHERE t.name = ? AND w.repo_name = ?)`
	s.sql(archive, "part", "backend")
	s.sql(archive, "whole", "backend")
	s.sql(archive, "whole", "frontend")
	st := s.store()
	defer st.Close()
	for _, name := range []string{"part", "whole"} {
		w, err := task.ResolveWorktree(st, "backend/"+name, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := snapshot.Save(st, w.TaskID.Qid(), snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "backend:terminal"}}}); err != nil {
			t.Fatal(err)
		}
	}

	snaps, ws, _ := restore.Restorable(st)
	var got []string
	for id := range snaps {
		got = append(got, ws[string(id)][0].SessionName())
	}
	if len(got) != 1 || got[0] != "part" {
		t.Errorf("Restorable = %v, want only part", got)
	}
}

// When building the session fails after its agents were planned (here,
// tmux refuses to tag the rebuilt session), resume still starts them:
// their records are already marked tried, so a second resume would start
// them fresh, without their conversations.
func TestResumeStartsTheAgentsEvenWhenBuildingFails(t *testing.T) {
	s := newSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[restore]\nallow = [\"agentx\"]\n")
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	// Every call goes to the real tmux on the sandbox's server, except
	// tagging a session once $HOME/fail-tmux exists.
	s.write("bin/tmux", `#!/bin/sh
if [ -e "$HOME/fail-tmux" ]; then
	set=; tag=
	for a in "$@"; do
		case "$a" in
		set-option) set=1 ;;
		@ws_session) tag=1 ;;
		esac
	done
	if [ -n "$set" ] && [ -n "$tag" ]; then
		echo "tmux shim: refusing to tag the session" >&2
		exit 1
	fi
fi
exec `+realTmux+` "$@"
`)
	if err := os.Chmod(s.path("bin/tmux"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.tmux("kill-session", "-t", "=feat")
	s.write("fail-tmux", "")
	s.restartWispd("PATH=" + s.path("bin") + ":" + os.Getenv("PATH")) // wispd runs tmux, and the shim
	marker := s.path("agent-started")
	agentBin := s.path("bin/agentx")
	s.write("bin/agentx", "#!/bin/sh\ntouch "+marker+"\n")

	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := task.ResolveWorktree(st, "backend/feat", "")
	if err != nil {
		t.Fatal(err)
	}
	snap := snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "backend:terminal", Panes: []snapshot.Pane{{ID: pane.ID(fakePane(1)), Dir: w.Path}}}}}
	if _, err := snapshot.Save(st, w.TaskID.Qid(), snap); err != nil {
		t.Fatal(err)
	}
	if err := pane.Register(st, pane.Pane{ID: pane.ID(fakePane(1)), SessionID: w.TaskID.Qid()}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(st, pane.ID(fakePane(1)), w.TaskID.Qid(), "agentx", agent.SourceStartup, ""); err != nil {
		t.Fatal(err)
	}
	if err := agent.SetResume(st, pane.ID(fakePane(1)), agent.Resume{Command: []string{agentBin, "--resume", "abc"}, Cwd: w.Path}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	resume := exec.Command(s.bin, "resume", "--no-attach", "feat")
	resume.Dir = s.home
	resume.Env = slices.Concat(s.env, []string{"PATH=" + s.path("bin") + ":" + os.Getenv("PATH")}, forbidStoreFor(resume.Args[1:]))
	out, err := resume.CombinedOutput()
	if err == nil {
		t.Fatalf("the failed build went unreported:\n%s", out)
	}
	if !strings.Contains(string(out), "refusing to tag") {
		t.Fatalf("resume failed, but not where the shim fails it:\n%s", out)
	}
	s.waitFor("the agent to start", func() bool { return exists(marker) })
}

// Two panes on one conversation: the one you used last resumes it. After
// tmux dies, every pane's status is cleared in whatever order; that order
// mustn't decide. And a conversation a running pane is in stays there.
func TestLoadRecordsResumesAConversationInThePaneUsedLast(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s1, s2 := fakeTask(1), fakeTask(2)
	for name, id := range map[string]string{"s1": s1, "s2": s2} {
		if _, err := st.DB.Exec("INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, ?, '/w', ?)", id, displayOf(id), "backend/"+name, sqlite.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB.Exec("INSERT INTO session (id, key, tmux_name) VALUES (?, ?, ?)", id, id, "backend/"+name); err != nil {
			t.Fatal(err)
		}
	}
	record := func(paneID, session, conversation string) {
		if err := pane.Register(st, pane.Pane{ID: pane.ID(paneID), SessionID: qid.Qid(session)}); err != nil {
			t.Fatal(err)
		}
		if _, err := agent.Start(st, pane.ID(paneID), qid.Qid(session), "claude", agent.SourceStartup, ""); err != nil {
			t.Fatal(err)
		}
		if err := agent.SetResume(st, pane.ID(paneID), agent.Resume{Command: []string{"claude", "--resume", conversation}}); err != nil {
			t.Fatal(err)
		}
		if err := domainconv.New(st, pane.ID(paneID), agent.Info{SessionID: conversation}); err != nil {
			t.Fatal(err)
		}
	}
	hook := func(paneID string, s status.Status) {
		if _, err := status.Set(st, status.Change{PaneID: pane.ID(paneID), Status: s, Source: status.SourceHook}); err != nil {
			t.Fatal(err)
		}
	}
	// p1 and p2 share conversation c; you used p2 last. The check then
	// cleared p2's status before p1's.
	p1, p2, p3, p4 := fakePane(1), fakePane(2), fakePane(3), fakePane(4)
	record(p1, s1, "c")
	record(p2, s1, "c")
	hook(p1, status.Working)
	hook(p2, status.Working)
	if err := status.Detach(st, pane.ID(p2), status.SourceCheck); err != nil {
		t.Fatal(err)
	}
	if err := status.Detach(st, pane.ID(p1), status.SourceCheck); err != nil {
		t.Fatal(err)
	}
	// p3 (being restored) and p4 (running now, in s2) share conversation d.
	record(p3, s1, "d")
	record(p4, s2, "d")
	live := s.tmux("display-message", "-p", "-t", "keep", "#{pane_id}")
	s.tmux("set-option", "-p", "-t", live, "@ws_pane", p4)
	if _, err := st.DB.Exec("UPDATE pane SET tmux_pane = ? WHERE id = ?", live, p4); err != nil {
		t.Fatal(err)
	}

	recs := resumeDeps(st, resume.Config{}).Records([]string{s1})
	if recs[p2].Duplicate || !recs[p1].Duplicate {
		t.Errorf("p1 duplicate %v, p2 duplicate %v: want p2, used last, to resume", recs[p1].Duplicate, recs[p2].Duplicate)
	}
	if !recs[p3].Duplicate {
		t.Error("p3 resumes a conversation p4 is running")
	}
}

// tmux's hooks register every new pane. While wisp rebuilds a session they
// mustn't give its panes ids of their own before wisp tags them with the
// snapshot's: each pane is registered once, under its old id.
func TestRebuildRegistersEachPaneOnceUnderItsOldID(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.tmux("kill-session", "-t", "=feat")
	if out, err := s.wisp(s.home, "tmux-init"); err != nil {
		t.Fatalf("wisp tmux-init: %v\n%s", err, out)
	}
	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w, err := task.ResolveWorktree(st, "backend/feat", "")
	if err != nil {
		t.Fatal(err)
	}
	var panes []snapshot.Pane
	want := map[string]bool{}
	for i := 1; i <= 6; i++ {
		id := fakePane(uint64(i))
		panes = append(panes, snapshot.Pane{ID: pane.ID(id), Dir: w.Path})
		want[id] = true
	}
	snap := snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "backend:terminal", Layout: "0000,200x60,0,0", Panes: panes}}}
	if _, err := snapshot.Save(st, w.TaskID.Qid(), snap); err != nil {
		t.Fatal(err)
	}

	if out, err := s.wisp(s.home, "resume", "--no-attach", "feat"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	s.waitForDetached() // the hooks' wisp processes

	live := map[string]bool{}
	for _, p := range strings.Split(s.tmux("list-panes", "-s", "-t", "=feat", "-F", "#{pane_id}"), "\n") {
		live[p] = true
	}
	rows, err := st.DB.Query("SELECT id, tmux_pane FROM pane WHERE session_id = ? AND tmux_pane IS NOT NULL", w.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, tp string
		if err := rows.Scan(&id, &tp); err != nil {
			t.Fatal(err)
		}
		if live[tp] && !want[id] {
			t.Errorf("pane %s is also registered as %s", tp, id)
		}
	}
}

// A session renamed in tmux (prefix + $) is still the worktree's: the
// check doesn't mark it stopped, and wisp resume switches to it rather
// than build a second one.
func TestARenamedSessionIsStillTheWorktrees(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.tmux("rename-session", "-t", "=feat", "mine")
	if out, err := s.wisp(s.home, "status-line"); err != nil {
		t.Fatalf("wisp status-line: %v\n%s", err, out)
	}
	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := task.ResolveWorktree(st, "backend/feat", "")
	if err != nil {
		t.Fatal(err)
	}
	row, _ := session.Get(st, w.TaskID.Qid())
	st.Close()
	if row.Stopped {
		t.Error("the check marked the renamed session stopped")
	}

	if out, err := s.wisp(s.home, "resume", "--no-attach", "feat"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	if s.hasSession("feat") {
		t.Error("wisp resume built a second session beside the renamed one")
	}
}

// After a reboot every pane is gone, and the check ends their agents.
// Restore reopens each pane's agent, so it goes on with its history.
func TestRestoreAfterARebootReopensEachPanesAgent(t *testing.T) {
	s := newSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[restore]\nallow = [\"agentx\"]\n")
	s.noClaude()
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.tmux("kill-session", "-t", "=feat")
	agentBin := s.path("bin/agentx")
	s.write("bin/agentx", "#!/bin/sh\nexit 0\n")

	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := task.ResolveWorktree(st, "backend/feat", "")
	if err != nil {
		t.Fatal(err)
	}
	snap := snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "backend:terminal", Panes: []snapshot.Pane{
		{ID: pane.ID(fakePane(1)), Dir: w.Path}, {ID: pane.ID(fakePane(2)), Dir: w.Path}}}}}
	if _, err := snapshot.Save(st, w.TaskID.Qid(), snap); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for i, label := range []string{"p1", "p2"} {
		p := fakePane(uint64(i + 1))
		// Live before the reboot, at a %N tmux no longer has.
		if err := pane.Register(st, pane.Pane{ID: pane.ID(p), SessionID: w.TaskID.Qid(), TmuxPane: fmt.Sprintf("%%90%d", i), Window: "@90"}); err != nil {
			t.Fatal(err)
		}
		id, err := agent.Start(st, pane.ID(p), w.TaskID.Qid(), "agentx", agent.SourceStartup, "")
		if err != nil {
			t.Fatal(err)
		}
		ids[p] = string(id)
		if err := agent.SetResume(st, pane.ID(p), agent.Resume{Command: []string{agentBin, "--resume", "c-" + label}, Cwd: w.Path}); err != nil {
			t.Fatal(err)
		}
		if err := domainconv.New(st, pane.ID(p), agent.Info{SessionID: "c-" + label}); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()

	s.statusLine()
	for p, id := range ids {
		if got := s.agentRow(id, "ended_at IS NOT NULL"); got != "1" {
			t.Fatalf("after the check, %s's agent ended: %s, want 1", p, got)
		}
	}

	resume := exec.Command(s.bin, "resume", "--no-attach", "feat")
	resume.Dir = s.home
	resume.Env = slices.Concat(s.env, []string{"PATH=" + s.path("bin") + ":" + os.Getenv("PATH")}, forbidStoreFor(resume.Args[1:]))
	if out, err := resume.CombinedOutput(); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	for p, id := range ids {
		if got := s.openAgents(p); got != "1" {
			t.Errorf("%s has %s open agents after restore, want 1", p, got)
		}
		if got := s.agentRow(id, "ended_at IS NULL AND pane_id = '"+p+"'"); got != "1" {
			t.Errorf("%s's agent %s wasn't reopened in it", p, id)
		}
	}
}

// The status check's snapshot of a session tagged before migration 16 is
// saved under its task, with its pane's qid, and the session isn't marked
// stopped: the check finds it running.
func TestCaptureSnapshotsKeepsSessionsTaggedBefore16Running(t *testing.T) {
	b := newBefore16(t, "", true, func(b *before16) []string {
		server := b.tmux("display-message", "-p", "#{start_time}")
		return []string{`INSERT INTO snapshot (session_id, layout, taken_at) VALUES ('k7wq2m3x',
			'{"server":"` + server + `","windows":[{"name":"closed","layout":"","panes":[{"id":"77777777","dir":"/"}]}]}',
			'2026-11-01T09:00:03.000000000Z')`}
	})
	t.Setenv("WISP_TMUX_SOCKET", b.sock)
	st, err := sqlite.Open(b.db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	captureSnapshots(st, processes())
	if got := b.read("SELECT stopped FROM session WHERE id = '" + b.taskQid + "'"); got != "0" {
		t.Errorf("session.stopped = %s, want 0", got)
	}
	snap, err := snapshot.Get(st, qid.Qid(b.taskQid))
	if err != nil || snap == nil || len(snap.Windows) != 1 || len(snap.Windows[0].Panes) != 1 {
		t.Fatalf("the snapshot of %s = %+v, %v; want one window with one pane", b.taskQid, snap, err)
	}
	if w := snap.Windows[0]; w.Name != "backend:terminal" || string(w.Panes[0].ID) != b.paneQid {
		t.Errorf("the snapshot's window %q holds pane %q; want backend:terminal with %s", w.Name, w.Panes[0].ID, b.paneQid)
	}
}

// After a reboot, a snapshot taken before migration 16 rebuilds its pane
// tagged with the pane's qid, and its agent resumes in it.
func TestRestoreFromASnapshotTakenBefore16(t *testing.T) {
	b := newBefore16(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[restore]\nallow = [\"agentx\"]\n", false, func(b *before16) []string {
		path := b.path("worktrees/feat/backend")
		return []string{
			`INSERT INTO snapshot (session_id, layout, taken_at) VALUES ('k7wq2m3x',
				'{"server":"100","windows":[{"name":"backend:terminal","layout":"","panes":[{"id":"77777777","dir":"` + path + `"}]}]}',
				'2026-11-01T09:00:03.000000000Z')`,
			`UPDATE agent SET resume_command = '["` + b.path("bin/agentx") + `","--resume","c"]', resume_cwd = '` + path + `',
				ended_at = '2026-11-01T10:00:00.000000000Z'`,
			`INSERT INTO conversation (agent_id, session_id, started_at) VALUES ('a3a3a3a3', 'c', '2026-11-01T09:00:02.000000000Z')`,
		}
	})
	b.write("bin/agentx", "#!/bin/sh\nexec sleep 600\n") // runs until tmux goes

	b.startWispd() // resume runs below without s.wisp
	resume := exec.Command(b.bin, "resume", "--no-attach", "feat")
	resume.Dir = b.home
	resume.Env = slices.Concat(b.env, []string{"PATH=" + b.path("bin") + ":" + os.Getenv("PATH")}, forbidStoreFor(resume.Args[1:]))
	if out, err := resume.CombinedOutput(); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	tp := b.pane("feat", "backend:terminal")
	if got := b.tmux("show-options", "-pqv", "-t", tp, "@ws_pane"); got != b.paneQid {
		t.Errorf("the rebuilt pane's @ws_pane = %q, want %s", got, b.paneQid)
	}
	if got := b.read("SELECT pane_id || ' ' || restore_state || ' ' || (ended_at IS NULL) FROM agent WHERE id = '" + b.agentQid + "'"); got != b.paneQid+" tried 1" {
		t.Errorf("the agent: %q, want open in %s with its restore tried", got, b.paneQid)
	}
}

// failSetup records a setup run of w whose command failed.
func failSetup(t *testing.T, st *sqlite.Store, w *task.Worktree) {
	t.Helper()
	if err := os.MkdirAll(w.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	id, err := setupruns.Begin(st, setupTarget(w))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := setupruns.Execute(context.Background(), st, id, []string{"exit 1"}, scripts.Env{WorktreePath: w.Path}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !setupruns.NeedsRerun(st, w.ID) {
		t.Fatalf("%s's setup needs no rerun, want its failed run rerun", w.Qualified())
	}
}

// noSetupRuns makes recording a setup run fail, as a database that can't
// be written would.
func noSetupRuns(t *testing.T, st *sqlite.Store) {
	t.Helper()
	if _, err := st.DB.Exec(`CREATE TRIGGER no_runs BEFORE INSERT ON setup_run BEGIN SELECT RAISE(ABORT, 'no setup runs'); END`); err != nil {
		t.Fatal(err)
	}
}

// Decision 8: resume --all lists a task whose setup run can't be recorded
// as skipped, with why, and goes on to the next: the rebuild fails before
// any window is made.
func TestResumeAllSkipsATaskWhoseSetupRunCantBegin(t *testing.T) {
	s := newSandbox(t, "setup = [\"true\"]\n")
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	s.repo("backend")
	for _, name := range []string{"a", "b"} {
		if out, err := s.wisp(s.path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add: %v\n%s", err, out)
		}
		s.tmux("kill-session", "-t", "="+name)
	}
	st := s.store()
	for _, name := range []string{"a", "b"} {
		w, err := task.ResolveWorktree(st, "backend/"+name, "")
		if err != nil {
			t.Fatal(err)
		}
		// Running when an earlier tmux server died; none runs now.
		if _, err := snapshot.Save(st, w.TaskID.Qid(), snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "backend:terminal"}}}); err != nil {
			t.Fatal(err)
		}
		failSetup(t, st, w)
	}
	noSetupRuns(t, st)
	st.Close()

	out, err := s.wisp(s.home, "resume", "--all", "--no-attach")
	if err != nil {
		t.Errorf("resume --all: %v, want the tasks skipped and no error\n%s", err, out)
	}
	skipped := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(line, "skipped: "); ok {
			for _, s := range strings.Split(rest, "; ") {
				name, why, _ := strings.Cut(s, ": ")
				skipped[name] = why
			}
		}
	}
	for _, name := range []string{"a", "b"} {
		if why, ok := skipped[name]; !ok || !strings.Contains(why, "no setup runs") {
			t.Errorf("%s skipped for %q, want no setup runs; resume --all printed:\n%s", name, why, out)
		}
		if s.hasSession(name) {
			t.Errorf("resume --all built %s, want no window made", name)
		}
	}
}

// A failed setup that can't be run again in a running session is wisp
// resume's error, as before wispd ran resumes: it exits with it, and
// says why.
func TestAResumeWhoseSetupCantRunAgainFails(t *testing.T) {
	s := newSandbox(t, "setup = [\"true\"]\n")
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	st := s.store()
	w, err := task.ResolveWorktree(st, "backend/feat", "")
	if err != nil {
		t.Fatal(err)
	}
	window := setupruns.WindowName(w.RepoName, w.InTask)
	_, _ = s.try(s.home, "tmux", "-L", s.sock, "kill-window", "-t", "=feat:"+window) // gone or never opened
	failSetup(t, st, w)
	noSetupRuns(t, st)
	st.Close()

	out, err := s.wisp(s.home, "resume", "feat", "--no-attach")
	var ee *exec.ExitError
	// The setup run's error, as the store gives it: the trigger's message
	// and SQLite's code for a trigger's RAISE.
	if !errors.As(err, &ee) || ee.ExitCode() != 1 || out != "wisp: constraint failed: no setup runs (1811)" {
		t.Errorf("wisp resume = %v, said %q; want exit 1 with the setup run's error, as before wispd ran resumes", err, out)
	}
}
