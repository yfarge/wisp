package command

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	domainconv "wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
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

	snaps, ws, _ := restorable(st)
	var got []string
	for id := range snaps {
		got = append(got, ws[string(id)][0].Name)
	}
	if len(got) != 1 || got[0] != "a" {
		t.Errorf("restorable = %v, want only a", got)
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

	snaps, ws, _ := restorable(st)
	var got []string
	for id := range snaps {
		got = append(got, ws[string(id)][0].SessionName())
	}
	if len(got) != 1 || got[0] != "part" {
		t.Errorf("restorable = %v, want only part", got)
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
	resume.Env = append(append([]string{}, s.env...), "PATH="+s.path("bin")+":"+os.Getenv("PATH"))
	out, err := resume.CombinedOutput()
	if err == nil {
		t.Fatalf("the failed build went unreported:\n%s", out)
	}
	if !strings.Contains(string(out), "refusing to tag") {
		t.Fatalf("resume failed, but not where the shim fails it:\n%s", out)
	}
	s.waitFor("the agent to start", func() bool { return exists(marker) })
}

// ps prints start times in the local time zone: a recorded agent mustn't
// look like a different process after the Mac changes zone.
func TestStartTimesDontDependOnTheTimeZone(t *testing.T) {
	pid := os.Getpid()
	t.Setenv("TZ", "America/Chicago")
	chicago := startTimes([]int{pid})[pid]
	t.Setenv("TZ", "Asia/Tokyo")
	tokyo := startTimes([]int{pid})[pid]
	if chicago == "" || chicago != tokyo {
		t.Errorf("start time %q in Chicago, %q in Tokyo", chicago, tokyo)
	}
}

// ps formats start times by the locale too, and a hook and the check can
// run with different ones.
func TestStartTimesDontDependOnTheLocale(t *testing.T) {
	pid := os.Getpid()
	t.Setenv("LC_ALL", "en_US.UTF-8")
	us := startTimes([]int{pid})[pid]
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	de := startTimes([]int{pid})[pid]
	if us == "" || us != de {
		t.Errorf("start time %q in en_US, %q in de_DE", us, de)
	}
}

// Records written before start times were zone-independent hold local
// time: they still match the agent that wrote them.
func TestAStartTimeInLocalTimeStillMatches(t *testing.T) {
	// Go reads TZ once, at start, so setting it here would change nothing:
	// set time.Local itself.
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = old })
	if !sameStart("Mon Dec 7 10:13:28 2026", "Mon Dec 7 16:13:28 2026") {
		t.Error("a local-time record doesn't match its UTC start time")
	}
	if sameStart("Mon Dec 7 10:13:29 2026", "Mon Dec 7 16:13:28 2026") {
		t.Error("another process's start time matches")
	}
	if !sameStart("Mon Dec 7 16:13:28 2026", "Mon Dec 7 16:13:28 2026") {
		t.Error("the same UTC start time doesn't match")
	}
}

// resume --all switches to the most recently active session it restored:
// one it skipped doesn't exist.
func TestResumeAllSwitchesToASessionItRestored(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	s.tmux("new-session", "-d", "-s", "b")
	ws := map[string][]*task.Worktree{
		"1": {{Name: "a", RepoName: "backend", TaskName: "a"}},
		"2": {{Name: "b", RepoName: "backend", TaskName: "b"}},
	}
	if got := firstRestored([]string{"1", "2"}, ws); got != "b" {
		t.Errorf("firstRestored = %q, want b (a was skipped)", got)
	}
	if got := firstRestored([]string{"1"}, ws); got != "" {
		t.Errorf("firstRestored = %q with nothing restored, want none", got)
	}
}

// A resumed agent failed when it's back at the shell soon after it
// started, or never starts; a shell slow to start (many at once on
// resume --all) isn't a failure, and neither is an agent quit later.
func TestResumeFailedTellsASlowStartFromAnExit(t *testing.T) {
	sec := func(f float64) time.Duration { return time.Duration(f * float64(time.Second)) }
	// pane gives the pane's foreground command at each moment.
	cases := []struct {
		name   string
		pane   func(at time.Duration) string
		failed bool
	}{
		{"the shell takes 4 s to start, then the agent runs", func(at time.Duration) string {
			if at < sec(4) {
				return "zsh"
			}
			return "claude"
		}, false},
		{"the agent exits a second after it started", func(at time.Duration) string {
			if at >= sec(0.5) && at < sec(1.5) {
				return "claude"
			}
			return "zsh"
		}, true},
		{"the agent never starts", func(time.Duration) string { return "zsh" }, true},
		{"you quit the agent after 10 s", func(at time.Duration) string {
			if at >= sec(0.5) && at < sec(10) {
				return "claude"
			}
			return "-zsh"
		}, false},
		{"the pane is gone", func(time.Duration) string { return "" }, false},
	}
	for _, c := range cases {
		var at time.Duration
		start := time.Unix(0, 0)
		foreground := func() (string, error) {
			if cmd := c.pane(at); cmd != "" {
				return cmd, nil
			}
			return "", os.ErrNotExist
		}
		now := func() time.Time { return start.Add(at) }
		sleep := func(d time.Duration) { at += d }
		if got := resumeFailed(foreground, now, sleep); got != c.failed {
			t.Errorf("%s: failed = %v, want %v", c.name, got, c.failed)
		}
	}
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

	recs := loadRecords(st, []string{s1})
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
	resume.Env = append(append([]string{}, s.env...), "PATH="+s.path("bin")+":"+os.Getenv("PATH"))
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
	resume.Env = append(append([]string{}, b.env...), "PATH="+b.path("bin")+":"+os.Getenv("PATH"))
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

// A _watch-agent started by a build from before migration 16 names its
// pane by the display id it had then. When the resume it watches fails
// after the new build is installed, it still marks that pane's restore
// failed.
func TestWatchAgentStartedBeforeTheUpgradeFindsItsPane(t *testing.T) {
	st, restoring, _ := twoConversations(t)
	if err := agent.MarkRestore(st, pane.ID(restoring), agent.RestoreTried); err != nil {
		t.Fatal(err)
	}
	markResumeFailed(st, displayOf(restoring), "%1", "")
	if r, err := agent.GetResume(st, pane.ID(restoring)); err != nil || r.RestoreState != agent.RestoreFailed {
		t.Errorf("restore state = %q, %v; want %q", r.RestoreState, err, agent.RestoreFailed)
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
	if _, err := setupruns.Execute(st, id, []string{"exit 1"}, scripts.Env{WorktreePath: w.Path}, io.Discard); err != nil {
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

// noTmux leaves no tmux on PATH: should a session be built after all, it
// fails at once rather than start a tmux server.
func noTmux(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

// Decision 8: a setup run that can't be recorded is buildSession's error,
// returned before any window is made.
func TestBuildSessionReturnsASetupRunThatCantBegin(t *testing.T) {
	isolatedState(t)
	st := openTestStore(t)
	w := addTaskWorktree(t, st, "backend", "A")
	failSetup(t, st, w)
	noSetupRuns(t, st)
	noTmux(t)
	cfg := &config.Config{Setup: []string{"true"}}
	starts, err := buildSession(st, cfg, []*task.Worktree{w}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "no setup runs") {
		t.Errorf("buildSession: %v, want the setup run's error, no setup runs", err)
	}
	if len(starts) != 0 {
		t.Errorf("%d agents to start, want none", len(starts))
	}
}

// Decision 8: resume --all lists a task whose setup run can't be recorded
// as skipped, with why, and goes on to the next.
func TestResumeAllSkipsATaskWhoseSetupRunCantBegin(t *testing.T) {
	home := isolatedState(t, `setup = ["true"]`)
	st, err := sqlite.Open(sqlite.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, name := range []string{"A", "B"} {
		folder := filepath.Join(home, "tasks", name)
		w := &task.Worktree{Name: name, Repo: "github.com/acme/backend", RepoName: "backend", Path: filepath.Join(folder, "backend")}
		if err := recordAdd(st, w, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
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
	noTmux(t)

	var resumeErr error
	out := stdoutOf(t, func() { resumeErr = resumeAll(true) })
	if resumeErr != nil {
		t.Errorf("resume --all: %v, want the tasks skipped and no error", resumeErr)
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
	for _, name := range []string{"A", "B"} {
		if why, ok := skipped[name]; !ok || !strings.Contains(why, "no setup runs") {
			t.Errorf("%s skipped for %q, want no setup runs; resume --all printed:\n%s", name, why, out)
		}
	}
}

// Decision 8: when migrate can't build a task's session again because its
// setup run can't be recorded, that is the error of its rebuild step,
// which parks the run, and wisp migrate reports it as that task's failure.
func TestMigrateResumeSessionFailsOnASetupRunThatCantBegin(t *testing.T) {
	isolatedState(t)
	st := openTestStore(t)
	w := addTaskWorktree(t, st, "backend", "A")
	failSetup(t, st, w)
	noSetupRuns(t, st)
	noTmux(t)
	ctx := actor.With(context.Background(), actor.Actor{Kind: actor.User})
	err := migrateSteps(st, &config.Config{Setup: []string{"true"}}).ResumeSession(ctx, w.TaskID)
	if err == nil || !strings.Contains(err.Error(), "no setup runs") {
		t.Errorf("ResumeSession: %v, want …no setup runs…", err)
	}
}

func TestSkipLineNamesTheTaskOnce(t *testing.T) {
	for _, c := range []struct{ err, want string }{
		{"a has a parked add run: wisp workflow show x", "a has a parked add run: wisp workflow show x"},
		{"database is locked", "a: database is locked"},
		{"ab has a parked add run", "a: ab has a parked add run"},
	} {
		if got := skipLine("a", fmt.Errorf("%s", c.err)); got != c.want {
			t.Errorf("skipLine(%q) = %q, want %q", c.err, got, c.want)
		}
	}
}

// Restore types each agent's command through wisp agent, so its agent
// gets a token, when the claude adapter recognises it: the line is built
// when it's typed, and the plan keeps the command as recorded. Nothing
// here types into a pane.
func TestStartAgentsTypesWispAgentClaude(t *testing.T) {
	starts := []agentStart{
		{tmuxPane: "%1", plan: snapshot.Plan{Kind: snapshot.Fresh, Command: "claude --model opus"}, reason: "transcript gone"},
		{tmuxPane: "%2", plan: snapshot.Plan{Kind: snapshot.Fresh, Command: "/usr/local/bin/claude --permission-mode=auto"}},
		{tmuxPane: "%3", plan: snapshot.Plan{Kind: snapshot.Fresh, Command: "agentx --resume abc"}},
	}
	typed := map[string]string{}
	var sum summary
	startAgents(starts, &sum, func(pane, line string) error { typed[pane] = line; return nil })
	wisp := shellQuote(process.Self())
	for pane, want := range map[string]string{
		"%1": wisp + " agent claude -- claude --model opus",
		"%2": wisp + " agent claude -- /usr/local/bin/claude --permission-mode=auto",
		"%3": "agentx --resume abc",
	} {
		if typed[pane] != want {
			t.Errorf("typed in %s: %q, want %q", pane, typed[pane], want)
		}
	}
	if starts[0].plan.Command != "claude --model opus" || len(sum.fresh) != 3 {
		t.Errorf("plan %q, %d started fresh: want the plan as recorded and 3", starts[0].plan.Command, len(sum.fresh))
	}
	// A resume's plan is typed the same way: the line keeps every flag.
	if got, want := agentLine("claude --resume abc --model opus"), wisp+" agent claude -- claude --resume abc --model opus"; got != want {
		t.Errorf("agentLine of a resume = %q, want %q", got, want)
	}
}
