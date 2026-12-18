package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/domain-orchestration/migrate"
	eventlog "wisp/lib/domain-platform-events/log"
	repopkg "wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
)

// migrateSandbox is a sandbox whose config has an old root, old/, beside
// the tasks folder, worktrees/.
func migrateSandbox(t *testing.T, config string) *sandbox {
	t.Helper()
	s := newSandbox(t, "")
	if config == "" {
		config = "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"
	}
	s.Write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\nworktree_dir = %q\n", s.Path("worktrees"), s.Path("old"))+config)
	return s
}

func (s *sandbox) store() *sqlite.Store {
	s.T.Helper()
	st, err := sqlite.Open(s.Path("state/wisp/wisp.db"))
	if err != nil {
		s.T.Fatal(err)
	}
	return st
}

// oldLone makes a lone worktree in the old layout, old/<repo>/<name> on
// branch name, recorded as the old wisp made it: its own task, named
// repo/name.
func (s *sandbox) oldLone(repo, name string) string {
	s.T.Helper()
	path := s.Path("old/" + repo + "/" + name)
	s.Run(s.Path("src/"+repo), "git", "worktree", "add", "-q", "-b", name, path)
	st := s.store()
	defer st.Close()
	w := &task.Worktree{Name: name, Repo: repopkg.Of(context.Background(), path), RepoName: repo, Path: path, CreatedAt: time.Now().UTC()}
	if err := migrate.SaveOldLayout(st)(w); err != nil {
		s.T.Fatal(err)
	}
	return path
}

// oldSession starts a task's session as the old wisp did: windows named
// without a repo, tagged with the task's id.
func (s *sandbox) oldSession(name, dir string, windows ...string) {
	s.T.Helper()
	st := s.store()
	t, err := task.FindTask(st, name)
	st.Close()
	if err != nil {
		s.T.Fatal(err)
	}
	if len(windows) == 0 {
		windows = []string{"terminal"}
	}
	s.Tmux("new-session", "-d", "-s", name, "-n", windows[0], "-c", dir)
	for _, w := range windows[1:] {
		s.Tmux("new-window", "-d", "-t", "="+name+":", "-n", w, "-c", dir)
	}
	s.Tmux("set-option", "-t", "="+name+":", "@ws_session", string(t.ID))
}

func (s *sandbox) migrate(args ...string) string {
	s.T.Helper()
	out, err := s.Wisp(s.Home, append([]string{"migrate"}, args...)...)
	if err != nil {
		s.T.Fatalf("wisp migrate %v: %v\n%s", args, err, out)
	}
	return out
}

// gitWorktrees is what git lists for a repo's worktrees.
func (s *sandbox) gitWorktrees(repo string) string {
	s.T.Helper()
	return s.Run(s.Path("src/"+repo), "git", "worktree", "list", "--porcelain")
}

func TestMigrateWithoutYesOnlyPrintsThePlan(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")

	out := s.migrate()
	if !strings.Contains(out, "backend/feat") || !strings.Contains(out, s.Path("worktrees/feat/backend")) || !strings.Contains(out, "--yes") {
		t.Errorf("the plan doesn't say what moves where, or how to run it:\n%s", out)
	}
	if !testkit.Exists(old) || testkit.Exists(s.Path("worktrees/feat")) || !s.HasRecord(old) {
		t.Error("wisp migrate without --yes moved something")
	}
}

func TestMigrateMovesALoneWorktreeIntoATask(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.Write("old/backend/feat/work.txt", "uncommitted")
	s.oldSession("backend/feat", old)

	out := s.migrate("--yes")

	wt := s.Path("worktrees/feat/backend")
	if testkit.Exists(old) || !testkit.Exists(filepath.Join(wt, "work.txt")) {
		t.Fatalf("the worktree didn't move to %s:\n%s", wt, out)
	}
	if !s.HasRecord(wt) || s.HasRecord(old) {
		t.Errorf("the record wasn't moved to %s: %+v", wt, s.listAll())
	}
	if list := s.gitWorktrees("backend"); !strings.Contains(list, "worktree "+wt+"\n") || strings.Contains(list, old) || strings.Contains(list, "prunable") {
		t.Errorf("git doesn't follow the move:\n%s", list)
	}
	if b := s.Run(wt, "git", "branch", "--show-current"); b != "feat" {
		t.Errorf("the worktree is on %q, want feat", b)
	}
	if s.HasSession("backend/feat") || !s.HasSession("feat") {
		t.Fatalf("the session wasn't rebuilt as feat:\n%s", s.Tmux("list-sessions"))
	}
	if got := s.windowsOf("feat"); got["backend:terminal"] != wt {
		t.Errorf("feat's windows = %v, want backend:terminal in %s", got, wt)
	}
	if !testkit.Exists(s.Path("worktrees/feat/.claude/settings.json")) {
		t.Error("the task's settings weren't written")
	}
	if got := s.events(eventlog.Migrated, "feat", ""); len(got) != 1 {
		t.Errorf("migrated events = %+v, want one", got)
	}
	if testkit.Exists(s.Path("old/backend")) {
		t.Error("the old repo folder, now empty, is still there")
	}
	if !strings.Contains(out, "worktree_dir") {
		t.Errorf("wisp migrate doesn't say to delete worktree_dir:\n%s", out)
	}
	if !strings.Contains(out, "mise trust") {
		t.Errorf("wisp migrate doesn't say moved worktrees may need mise trust again:\n%s", out)
	}
	// It's a task now: commands that change tasks take it.
	if out, err := s.Wisp(s.Home, "archive", "feat"); err != nil {
		t.Errorf("wisp archive feat: %v\n%s", err, out)
	}

	// Running it again finds nothing to do and changes nothing.
	again := s.migrate("--yes")
	if !strings.Contains(again, "nothing to migrate") {
		t.Errorf("a second run:\n%s", again)
	}
	if got := s.events(eventlog.Migrated, "feat", ""); len(got) != 1 {
		t.Errorf("after a second run, migrated events = %d, want one", len(got))
	}
}

// oldTask makes a task from the old layout: old/<name>, holding a
// worktree of each repo on branch name.
func (s *sandbox) oldTask(name string, repos ...string) string {
	s.T.Helper()
	folder := s.Path("old/" + name)
	st := s.store()
	defer st.Close()
	for _, r := range repos {
		path := filepath.Join(folder, r)
		s.Run(s.Path("src/"+r), "git", "worktree", "add", "-q", "-b", name, path)
		w := &task.Worktree{Name: name, Repo: repopkg.Of(context.Background(), path), RepoName: r, Path: path, CreatedAt: time.Now().UTC()}
		if err := addtest.Record(st, w, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
			s.T.Fatal(err)
		}
	}
	return folder
}

func TestMigrateMovesATaskFolder(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	s.Repo("frontend")
	old := s.oldTask("fix-login", "backend", "frontend")
	s.Write("old/fix-login/notes.md", "mine")

	s.migrate("--yes")

	folder := s.Path("worktrees/fix-login")
	if testkit.Exists(old) || !testkit.Exists(filepath.Join(folder, "notes.md")) {
		t.Fatalf("%s didn't move to %s", old, folder)
	}
	for _, r := range []string{"backend", "frontend"} {
		wt := filepath.Join(folder, r)
		if !s.HasRecord(wt) {
			t.Errorf("no record at %s: %+v", wt, s.listAll())
		}
		if list := s.gitWorktrees(r); !strings.Contains(list, "worktree "+wt+"\n") || strings.Contains(list, old) {
			t.Errorf("git doesn't follow %s's move:\n%s", r, list)
		}
	}
	if !testkit.Exists(filepath.Join(folder, ".claude", "settings.json")) {
		t.Error("the task's settings weren't written")
	}
	if got := s.events(eventlog.Migrated, "fix-login", ""); len(got) != 1 {
		t.Errorf("migrated events = %+v, want one", got)
	}
}

// fakeClaude is a config whose agent window runs a script standing in for
// Claude: it appends its folder and arguments to <home>/argv, and waits.
func (s *sandbox) fakeClaude() string {
	s.Write("bin/fakeagent", "#!/bin/sh\nprintf '%s %s\\n' \"$PWD\" \"$*\" >> "+s.Path("argv")+"\nsleep 600\n")
	if err := os.Chmod(s.Path("bin/fakeagent"), 0o755); err != nil {
		s.T.Fatal(err)
	}
	return "[restore]\nallow = [\"fakeagent\"]\n" +
		"[[windows]]\nname = \"agent\"\ncommand = " + `"` + s.Path("bin/fakeagent") + `"` + "\n" +
		"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"
}

func TestMigrateResumesAgentsInTheirConversations(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\nworktree_dir = %q\n", s.Path("worktrees"), s.Path("old"))+s.fakeClaude())
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old, "agent", "terminal")

	// The agent pane, with Claude's record of its conversation, kept in
	// the project folder Claude names after the folder it ran in.
	projects := s.Path(".claude/projects")
	transcript := filepath.Join(projects, claudeh.ProjectFolderName(old), "abc.jsonl")
	s.Write(strings.TrimPrefix(transcript, s.Home+"/"), "{}\n")
	tmuxPane := s.Pane("backend/feat", "agent")
	s.Tmux("set-option", "-p", "-t", tmuxPane, "@ws_pane", fakePane(1))
	st := s.store()
	tk, _ := task.FindTask(st, "backend/feat")
	if err := pane.Register(st, pane.Pane{ID: pane.ID(fakePane(1)), SessionID: tk.ID.Qid(), TmuxPane: tmuxPane}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(st, pane.ID(fakePane(1)), tk.ID.Qid(), "claude", agent.SourceStartup, ""); err != nil {
		t.Fatal(err)
	}
	if err := agent.SetResume(st, pane.ID(fakePane(1)), agent.Resume{Command: []string{s.Path("bin/fakeagent"), "--resume", "abc"}, Cwd: old}); err != nil {
		t.Fatal(err)
	}
	if err := conversation.New(st, pane.ID(fakePane(1)), agent.Info{SessionID: "abc", TranscriptPath: transcript}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	s.migrate("--yes")

	folder := s.Path("worktrees/feat")
	link := filepath.Join(projects, claudeh.ProjectFolderName(folder))
	if got, err := os.Readlink(link); err != nil || got != claudeh.ProjectFolderName(old) {
		t.Errorf("%s links to %q (%v), want %s", link, got, err, claudeh.ProjectFolderName(old))
	}
	s.WaitFor("the agent to resume", func() bool { return strings.Contains(s.argv(), "--resume abc") })
	if got, want := strings.TrimSpace(s.argv()), folder+" --resume abc"; got != want {
		t.Errorf("the agent ran as %q, want %q: at the task folder, in its conversation", got, want)
	}
	if got := s.windowsOf("feat"); got["agent"] == "" || got["backend:terminal"] == "" {
		t.Errorf("feat's windows = %v, want agent and backend:terminal", got)
	}
}

// at19 puts the sandbox's database back as a build at migration 19 left
// it, with migrate's three progress columns and no migration 20, then runs
// sets, which set them. It stops the sandbox's wispd, as installing a new
// build does: the next wispd, which the next wisp starts, runs migration
// 20, which turns the progress into a parked migrate run (Decision 21). A
// test may run it itself, with s.store, before then.
func (s *sandbox) at19(sets ...string) {
	s.T.Helper()
	s.StopWispd()
	st := s.store()
	defer st.Close()
	for _, q := range append([]string{
		"ALTER TABLE task ADD COLUMN migrate_rebuild INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE task ADD COLUMN migrate_finish INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE task ADD COLUMN migrate_name TEXT",
		"DELETE FROM migration WHERE id = 20",
	}, sets...) {
		if _, err := st.DB.Exec(q); err != nil {
			s.T.Fatalf("%s: %v", q, err)
		}
	}
}

// converted checks that migration 20 converted the progress columns: it
// kept wisp-before-20.db, and made a migrate run, which has its task's
// display id (finding 31), and which wisp migrate finished.
func (s *sandbox) converted() {
	s.T.Helper()
	if !testkit.Exists(s.Path("state/wisp/backups/wisp-before-20.db")) {
		s.T.Error("migration 20 kept no wisp-before-20.db")
	}
	got := s.query("SELECT group_concat(r.state) FROM workflow_run r JOIN task t ON t.id = r.task_id WHERE r.display_id = t.display_id")
	if got != "completed" {
		s.T.Errorf("the converted runs are %q, want one, completed", got)
	}
}

// pauseMigrate is the failpoint that pauses wisp migrate's run after this
// step.
func pauseMigrate(step string) string { return "WISP_FAIL_ACTIVITY=migrate/" + step + "=pause" }

// killMigrateAt runs wisp migrate --yes with args until its run, in
// wispd, has done step, where wispd dies (the die failpoint), as a crash would: the run
// is left with an owner that no longer runs. The wisp migrate this test
// started is killed too, by its pid, and the sandbox's wispd is let go:
// the next wisp starts another, which finishes the run as it starts.
func (s *sandbox) killMigrateAt(step string, args ...string) {
	s.T.Helper()
	s.killMigrateWith(nil, step, args...)
}

// killMigrateWith is killMigrateAt, with env added to the wisp migrate's.
func (s *sandbox) killMigrateWith(env []string, step string, args ...string) {
	s.T.Helper()
	s.StartWispd()
	old := s.Wispd
	w := s.start(append([]string{"WISP_FAIL_ACTIVITY=migrate/" + step + "=die"}, env...), append([]string{"migrate", "--yes"}, args...)...)
	if code := old.ExitCode(s.T); code != -1 {
		s.T.Fatalf("wispd exited %d, want -1: killed after %s", code, step)
	}
	w.signal(syscall.SIGKILL)
	w.wait()
	s.StopWispd()
	if got := s.query("SELECT state || ' ' || (SELECT name FROM workflow_activity a WHERE a.run_id = r.id AND a.state = 'started') FROM workflow_run r WHERE workflow = 'migrate'"); got != "running "+step {
		s.T.Fatalf("the killed migrate's run is %q, want running at %s", got, step)
	}
}

// nextWispdFinishesMigrate starts the sandbox's next wispd, as launchd
// does, and waits for it to finish the migrate run killMigrateAt cut
// short, which it resumes as it starts.
func (s *sandbox) nextWispdFinishesMigrate() {
	s.T.Helper()
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate' AND ended_at IS NULL")
	s.RestartWispd()
	s.WaitFor("the next wispd to finish the migrate", func() bool {
		return s.query("SELECT count(*) FROM workflow_run WHERE workflow = 'migrate' AND ended_at IS NULL") == "0"
	})
	if want := "wispd: resuming " + id + " (migrate of "; !strings.Contains(s.Wispd.Log(), want) {
		s.T.Errorf("wispd's log doesn't say %q:\n%s", want, s.Wispd.Log())
	}
}

// A Ctrl-C while wisp migrate moves its first task undoes that task's
// run (its folder goes back, git is told, its session starts again) and
// stops the migrate there: the second task waits for the next run.
func TestMigrateCtrlCUndoesTheTaskInHandAndStops(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	feat := s.oldLone("backend", "feat")
	other := s.oldLone("backend", "other")
	s.oldSession("backend/feat", feat)
	// The snapshots wisp snapshot asks for, taken now.
	s.chore("snapshot")

	w := s.start([]string{pauseMigrate("move")}, "migrate", "--yes")
	pause := s.waitForPause()
	w.signal(os.Interrupt) // wisp's own pid: it asks wispd to cancel the run
	s.WaitFor("wispd to take the cancel", func() bool {
		return s.query("SELECT cancel FROM workflow_run WHERE workflow = 'migrate'") == "1"
	})
	os.Remove(pause)
	out, code := w.wait()

	if code != 1 || !strings.Contains(out, "wisp: stopped; run wisp migrate again to move the rest") {
		t.Errorf("exit %d, want 1 saying it stopped:\n%s", code, out)
	}
	if !testkit.Exists(feat) || !s.HasRecord(feat) || testkit.Exists(s.Path("worktrees/feat")) {
		t.Errorf("feat isn't back where it was:\n%s", out)
	}
	if list := s.gitWorktrees("backend"); !strings.Contains(list, "worktree "+feat+"\n") || strings.Contains(list, "prunable") {
		t.Errorf("git doesn't have feat at its old place:\n%s", list)
	}
	if !s.HasSession("backend/feat") {
		t.Errorf("feat's session isn't running again:\n%s", s.Tmux("list-sessions"))
	}
	if got := s.query("SELECT group_concat(task || ' ' || state) FROM workflow_run WHERE workflow = 'migrate'"); got != "backend/feat cancelled" {
		t.Errorf("the migrate runs are %q, want feat's alone, cancelled", got)
	}
	if !testkit.Exists(other) || !s.HasRecord(other) {
		t.Error("other moved")
	}
}

// A hang-up while wisp migrate moves a task stops it watching: the run
// goes on in wispd to its end, under the name it started with, and the
// migrate stops there. The next wisp migrate moves the rest.
func TestAMigrateHangUpLeavesTheRunGoingOnInWispd(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	feat := s.oldLone("backend", "feat")
	other := s.oldLone("backend", "other")

	w := s.start([]string{pauseMigrate("move")}, "migrate", "--yes", "--name", "backend/feat=feat-b")
	pause := s.waitForPause()
	w.signal(syscall.SIGHUP) // wisp's own pid
	out, code := w.wait()
	os.Remove(pause)

	if code != 1 || !strings.Contains(out, "wisp: stopped; run wisp migrate again to move the rest") {
		t.Errorf("exit %d, want 1 saying it stopped:\n%s", code, out)
	}
	s.WaitFor("feat's run to complete in wispd", func() bool {
		return s.query("SELECT state FROM workflow_run WHERE workflow = 'migrate'") == "completed"
	})
	if wt := s.Path("worktrees/feat-b/backend"); !s.HasRecord(wt) || testkit.Exists(feat) {
		t.Errorf("feat wasn't moved as feat-b:\n%s", out)
	}
	if !testkit.Exists(other) {
		t.Error("other moved")
	}

	again := s.migrate("--yes")

	if !s.HasRecord(s.Path("worktrees/other/backend")) {
		t.Errorf("other wasn't moved:\n%s", again)
	}
	if got := s.query("SELECT group_concat(state) FROM workflow_run WHERE workflow = 'migrate' AND ended_at IS NULL"); got != "" {
		t.Errorf("a migrate run is still %s", got)
	}
}

// migratedOnce checks that wisp migrate finished its run, recorded the
// move once, and that running it again finds nothing.
func (s *sandbox) migratedOnce(task string) {
	s.T.Helper()
	if got := s.query("SELECT group_concat(state) FROM workflow_run WHERE workflow = 'migrate' AND ended_at IS NULL"); got != "" {
		s.T.Errorf("a migrate run is still %s", got)
	}
	if got := s.events(eventlog.Migrated, task, ""); len(got) != 1 {
		s.T.Errorf("migrated events = %d, want one", len(got))
	}
	if again := s.migrate("--yes"); !strings.Contains(again, "nothing to migrate") {
		s.T.Errorf("a run after it finished:\n%s", again)
	}
}

// A move cut short after the folder moved, before git and the records
// followed: the next wisp migrate finishes it. Cut short by an old build
// (its progress converted by migration 20), or with no progress recorded
// at all; or by wispd crashing during the run, which the next wispd
// finishes as it starts.
func TestMigrateFinishesAMoveInterruptedAfterTheRename(t *testing.T) {
	for _, how := range []string{"converted", "killed", "unrecorded"} {
		t.Run(how, func(t *testing.T) {
			s := migrateSandbox(t, "")
			s.Repo("backend")
			old := s.oldLone("backend", "feat")
			wt := s.Path("worktrees/feat/backend")
			switch how {
			case "killed":
				s.killMigrateAt("move")
			default:
				// git and the record still have the old place.
				if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(old, wt); err != nil {
					t.Fatal(err)
				}
				if how == "converted" {
					s.at19(`UPDATE task SET migrate_name = 'feat' WHERE name = 'backend/feat'`)
				}
			}
			if testkit.Exists(old) || !testkit.Exists(wt) {
				t.Fatalf("the folder isn't at %s alone before the next migrate", wt)
			}
			if how == "killed" {
				s.nextWispdFinishesMigrate()
			}

			out := s.migrate("--yes")

			if !s.HasRecord(wt) || s.HasRecord(old) {
				t.Errorf("the record wasn't moved to %s:\n%s", wt, out)
			}
			if list := s.gitWorktrees("backend"); !strings.Contains(list, "worktree "+wt+"\n") || strings.Contains(list, "prunable") {
				t.Errorf("git wasn't repaired:\n%s", list)
			}
			if b := s.Run(wt, "git", "branch", "--show-current"); b != "feat" {
				t.Errorf("the worktree is on %q, want feat", b)
			}
			if how == "converted" {
				s.converted()
			}
			s.migratedOnce("feat")
		})
	}
}

// A run stopped after stopping a session, before moving anything: the
// next run moves it and starts the session again. Cut short by an old
// build, whose rebuild mark migration 20 converts (it set no name: the
// worktree's own is used); or by wispd crashing during the run, which the
// next wispd finishes as it starts.
func TestMigrateRebuildsASessionItStoppedBeforeTheInterruption(t *testing.T) {
	for _, how := range []string{"converted", "killed"} {
		t.Run(how, func(t *testing.T) {
			s := migrateSandbox(t, "")
			s.Repo("backend")
			old := s.oldLone("backend", "feat")
			s.oldSession("backend/feat", old)
			// The snapshots wisp snapshot asks for, taken now.
			s.chore("snapshot")
			switch how {
			case "killed":
				s.killMigrateAt("stop")
			default:
				s.Tmux("kill-session", "-t", "=backend/feat:")
				s.at19(`UPDATE task SET migrate_rebuild = 1 WHERE name = 'backend/feat'`)
			}
			if s.HasSession("backend/feat") {
				t.Fatal("the session runs before the next migrate")
			}
			if how == "killed" {
				s.nextWispdFinishesMigrate()
			}

			s.migrate("--yes")

			if !s.HasRecord(s.Path("worktrees/feat/backend")) {
				t.Fatal("feat wasn't moved")
			}
			if !s.HasSession("feat") {
				t.Errorf("the session migrate stopped wasn't started again:\n%s", s.Tmux("list-sessions"))
			}
			if how == "converted" {
				s.converted()
			}
			s.migratedOnce("feat")
		})
	}
}

// A run stopped after moving the records, before the task's settings
// and session: the next run finishes them, and records the move once.
// Cut short by an old build, whose finish and rebuild marks migration 20
// converts; or by wispd crashing during the run, which the next wispd
// finishes as it starts.
func TestMigrateFinishesATaskWhoseRecordsMovedBeforeTheInterruption(t *testing.T) {
	for _, how := range []string{"converted", "killed"} {
		t.Run(how, func(t *testing.T) {
			s := migrateSandbox(t, "")
			s.Repo("backend")
			old := s.oldLone("backend", "feat")
			s.oldSession("backend/feat", old)
			folder := s.Path("worktrees/feat")
			settings := filepath.Join(folder, ".claude", "settings.json")
			switch how {
			case "killed":
				s.killMigrateAt("settings")
			default:
				// The old build's state: everything moved, its event
				// recorded, the settings not written and the session not
				// started again, marked finish and rebuild, and no run.
				w := s.start([]string{"WISP_FAIL_ACTIVITY=migrate/settings=conflict"}, "migrate", "--yes")
				if out, code := w.wait(); code == 0 {
					t.Fatalf("the migrate that parks after the records exited 0:\n%s", out)
				}
				if err := os.Remove(settings); err != nil {
					t.Fatal(err)
				}
				s.SQL("DELETE FROM workflow_run")
				s.at19(`UPDATE task SET migrate_rebuild = 1, migrate_finish = 1, migrate_name = 'feat' WHERE name = 'feat'`)
				if testkit.Exists(settings) {
					t.Fatal("the settings are there before the next migrate")
				}
			}
			if s.HasSession("feat") || s.HasSession("backend/feat") || !s.HasRecord(s.Path("worktrees/feat/backend")) {
				t.Fatalf("before the next migrate, the session runs or the record didn't move:\n%s", s.Tmux("list-sessions"))
			}
			if how == "killed" {
				s.nextWispdFinishesMigrate()
			}

			s.migrate("--yes")

			if !s.HasSession("feat") {
				t.Errorf("the session wasn't started again:\n%s", s.Tmux("list-sessions"))
			}
			if !testkit.Exists(settings) {
				t.Error("the task's settings weren't written")
			}
			if how == "converted" {
				s.converted()
			}
			s.migratedOnce("feat")
		})
	}
}

// A --name other than the one a migrate cut short is moving the task
// under is a conflict, naming both: the run can't change its name.
func TestMigrateWithAnotherNameThanTheParkedRunIsAConflict(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.at19(`UPDATE task SET migrate_name = 'feat-b' WHERE name = 'backend/feat'`)

	_, stderr, code := s.WispSplit("migrate --name", s.Home, nil, "", "migrate", "--yes", "--name", "backend/feat=feat-c")

	if code != 1 || !strings.Contains(stderr, "feat-b") || !strings.Contains(stderr, "feat-c") {
		t.Errorf("exit %d, want 1 with a conflict naming feat-b and feat-c:\n%s", code, stderr)
	}
	if !testkit.Exists(old) || !s.HasRecord(old) || testkit.Exists(s.Path("worktrees/feat-c")) || testkit.Exists(s.Path("worktrees/feat-b")) {
		t.Error("it moved the worktree")
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'migrate'"); got != "parked" {
		t.Errorf("the converted run is %q, want it left parked", got)
	}
}

// A migrate run cancelled partway through its undo, parked there, is
// finished by the next wisp migrate first, saying so in one line; one cut
// short there the next wispd finishes as it starts. Its undo puts the
// task back, and the task then moves in a fresh
// run, under any name, as the name the undone run recorded is gone with
// it.
func TestMigrateFinishesAnUndoUnderWayFirst(t *testing.T) {
	for _, how := range []string{"cut short", "parked"} {
		t.Run(how, func(t *testing.T) {
			s := migrateSandbox(t, "")
			s.Repo("backend")
			old := s.oldLone("backend", "feat")
			s.killMigrateAt("move", "--name", "backend/feat=feat-b")
			// Cancelled, then cut short or parked before its undo of move.
			undoing := "UPDATE workflow_run SET state = 'undoing', undo = 1, cancel = 1 WHERE workflow = 'migrate'"
			if how == "parked" {
				undoing = `UPDATE workflow_run SET state = 'parked', undo = 1, cancel = 1, owner_pid = NULL, owner_started = NULL,
					parked_seq = (SELECT seq FROM workflow_activity a WHERE a.run_id = workflow_run.id AND a.name = 'move'),
					reason = 'stopped while undoing' WHERE workflow = 'migrate'`
			}
			s.query(undoing)
			id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate'")
			if testkit.Exists(old) {
				t.Fatal("the killed migrate didn't move feat")
			}
			if how == "parked" {
				// The plan says the task moves once that undo finishes.
				note := "(once the undo of its migrate run " + id + " finishes)"
				if plan := s.migrate(); !strings.Contains(plan, "  backend/feat → "+s.Path("worktrees/feat/backend")+" "+note+"\n") {
					t.Errorf("the plan doesn't say %q:\n%s", note, plan)
				}
			}

			stdout, stderr, code := s.WispSplit("migrate --yes", s.Home, nil, "", "migrate", "--yes", "--name", "backend/feat=feat-c")

			if code != 0 {
				t.Fatalf("exit %d:\n%s\n%s", code, stdout, stderr)
			}
			// A run cut short in its undo the next wispd finishes as it
			// starts: wisp migrate follows it, or finds it done.
			line := "wisp: finishing the undo of the migrate of backend/feat first (run " + id + ")\n"
			if n := strings.Count(stderr, line); n != 1 && (how == "parked" || n > 1) {
				t.Errorf("stderr says %d times %q, want once:\n%s", n, line, stderr)
			}
			if got := s.query("SELECT group_concat(state, ' ') FROM (SELECT state FROM workflow_run WHERE workflow = 'migrate' ORDER BY started_at)"); got != "cancelled completed" {
				t.Errorf("the migrate runs are %q, want the undone one cancelled, then a fresh one completed", got)
			}
			if wt := s.Path("worktrees/feat-c/backend"); !s.HasRecord(wt) || testkit.Exists(old) || testkit.Exists(s.Path("worktrees/feat-b")) {
				t.Errorf("feat wasn't moved as feat-c:\n%s\n%s", stdout, stderr)
			}
		})
	}
}

// A converted run resumed by wisp workflow resume runs in wispd, with
// wispd's environment less its secrets and the resumer's secrets, as it
// stored none (F28): its session is rebuilt on the sandbox's tmux server.
func TestAConvertedMigrateResumesInWispd(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	// The snapshots wisp snapshot asks for, taken now.
	s.chore("snapshot")
	s.Tmux("kill-session", "-t", "=backend/feat:")
	s.at19(`UPDATE task SET migrate_rebuild = 1, migrate_name = 'feat' WHERE name = 'backend/feat'`)
	if out, err := s.Wisp(s.Home, "workflow", "list"); err != nil { // migration 20 runs here
		t.Fatalf("wisp workflow list: %v\n%s", err, out)
	}
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate'")
	if got := s.query("SELECT env IS NULL FROM workflow_run WHERE display_id = '" + id + "'"); got != "1" {
		t.Fatalf("the converted run's env is stored (%s), want none", got)
	}

	if out, err := s.Wisp(s.Home, "workflow", "resume", id); err != nil {
		t.Fatalf("wisp workflow resume: %v\n%s", err, out)
	}

	if got := s.query("SELECT state FROM workflow_run WHERE display_id = '" + id + "'"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
	if !s.HasRecord(s.Path("worktrees/feat/backend")) || !s.HasSession("feat") {
		t.Errorf("feat wasn't moved, or its session wasn't started again on the sandbox's server:\n%s", s.Tmux("list-sessions"))
	}
}

// wispd executes one migrate run at a time: a second, resumed while the
// first executes, waits its turn, saying so, and moves nothing until the
// first has ended. Then both complete.
func TestTwoMigratesQueueInWispd(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	feat := s.oldLone("backend", "feat")
	other := s.oldLone("backend", "other")
	s.at19(`UPDATE task SET migrate_name = 'feat' WHERE name = 'backend/feat'`,
		`UPDATE task SET migrate_name = 'other' WHERE name = 'backend/other'`)
	if out, err := s.Wisp(s.Home, "workflow", "list"); err != nil { // migration 20 runs here
		t.Fatalf("wisp workflow list: %v\n%s", err, out)
	}
	idOf := func(name string) string {
		return s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate' AND task = '" + name + "'")
	}
	first, second := idOf("backend/feat"), idOf("backend/other")

	w1 := s.start([]string{pauseMigrate("move")}, "workflow", "resume", first)
	pause := s.waitForPause()
	w2 := s.start(nil, "workflow", "resume", second)
	w2.waitForLine("wisp: waiting for wisp migrate")
	if got := s.query("SELECT state FROM workflow_run WHERE display_id = '" + second + "'"); got != "parked" || !testkit.Exists(other) {
		t.Fatalf("the second run is %q, or other moved, while the first executes: want it waiting, parked", got)
	}
	os.Remove(pause)

	for _, w := range []*runningWisp{w1, w2} {
		if out, code := w.wait(); code != 0 {
			t.Fatalf("wisp workflow resume exited %d:\n%s", code, out)
		}
	}
	if out := w1.output(); strings.Contains(out, "waiting for wisp migrate") {
		t.Errorf("the first resume says it waits:\n%s", out)
	}
	if got := s.query("SELECT group_concat(state) FROM workflow_run WHERE workflow = 'migrate'"); got != "completed,completed" {
		t.Errorf("the migrate runs are %q, want both completed", got)
	}
	for old, wt := range map[string]string{feat: s.Path("worktrees/feat/backend"), other: s.Path("worktrees/other/backend")} {
		if testkit.Exists(old) || !s.HasRecord(wt) {
			t.Errorf("%s wasn't moved to %s", old, wt)
		}
	}
}

func TestMigrateStopsOnTwoLoneWorktreesWithOneName(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	s.Repo("frontend")
	b := s.oldLone("backend", "feat")
	f := s.oldLone("frontend", "feat")

	out := s.migrate("--yes")

	if !strings.Contains(out, "two worktrees called feat (in backend, frontend) would become one task: rename one first; rerun with --name backend/feat=feat-backend") {
		t.Errorf("wisp migrate doesn't say why it stopped:\n%s", out)
	}
	for _, p := range []string{b, f} {
		if !testkit.Exists(p) || !s.HasRecord(p) {
			t.Errorf("%s or its record moved", p)
		}
	}
	if testkit.Exists(s.Path("worktrees/feat")) {
		t.Error("a task feat was made")
	}
	if strings.Contains(out, "delete worktree_dir") {
		t.Errorf("wisp migrate says to delete worktree_dir with worktrees left in it:\n%s", out)
	}
}

func TestMigrateIsRefusedForAgents(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")

	for _, args := range [][]string{{"migrate"}, {"migrate", "--yes"}} {
		out, err := s.asAgent(s.Home, args...)
		if err == nil || !strings.Contains(out, "agents can't") || !strings.Contains(out, "ask the user") {
			t.Errorf("an agent's wisp %v: err = %v, want a refusal\n%s", args, err, out)
		}
	}
	if !testkit.Exists(old) || !s.HasRecord(old) {
		t.Error("an agent's wisp migrate moved the worktree")
	}
}

func TestMigrateMovesTheOldTrashAndListsWhatItDoesntManage(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	s.oldLone("backend", "feat")
	s.Write("old/.trash/backend-gone-20260101-000000/file", "x")
	s.Write("old/notes.txt", "mine")
	s.Write("old/backend/stray/file", "mine")

	out := s.migrate("--yes")

	if testkit.Exists(s.Path("old/.trash/backend-gone-20260101-000000")) {
		t.Error("the old trash's entry is still there")
	}
	for _, p := range []string{"old/notes.txt", "old/backend/stray"} {
		if !testkit.Exists(s.Path(p)) {
			t.Errorf("%s went", p)
		}
		if !strings.Contains(out, s.Path(p)) {
			t.Errorf("wisp migrate doesn't list %s, which it doesn't manage:\n%s", p, out)
		}
	}
}

// wisp migrate run from inside a task's session moves that task last, in
// wispd, which it leaves the run to.
func TestMigrateRunFromInsideATaskMovesItLast(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	feat := s.oldLone("backend", "feat")
	other := s.oldLone("backend", "other")
	s.oldSession("backend/feat", feat)
	s.Attach("backend/feat")
	out := s.Path("migrate.out")

	// The move of feat, its own, goes on in wispd, which switches the
	// terminal away before it stops feat's session.
	s.TypeIn(s.Pane("backend/feat", "terminal"), s.Bin+" migrate --yes >"+out+" 2>&1")

	s.WaitFor("other to move", func() bool { return s.HasRecord(s.Path("worktrees/other/backend")) && !testkit.Exists(other) })
	s.WaitFor("feat to move", func() bool { return s.HasRecord(s.Path("worktrees/feat/backend")) })
	s.WaitFor("feat's session to start again", func() bool { return s.HasSession("feat") })
	s.WaitFor("the terminal to come back to feat", func() bool {
		out, _ := s.Try(s.Home, "tmux", "-L", s.Sock, "list-clients", "-F", "#{client_session}")
		return out == "feat"
	})
	s.WaitFor("feat's run to complete", func() bool {
		return s.query("SELECT group_concat(state) FROM workflow_run WHERE workflow = 'migrate' AND task = 'backend/feat'") == "completed"
	})
	if testkit.Exists(feat) {
		t.Error("feat's old folder is still there")
	}
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate' AND task = 'backend/feat'")
	if b, err := os.ReadFile(out); err != nil || !strings.Contains(string(b), "wisp: migrate goes on in wispd: wisp workflow show "+id+"\n") {
		t.Errorf("wisp migrate said (%v):\n%s\nwant the line saying feat's move goes on in wispd", err, b)
	}
	if testkit.Exists(s.Path("state/wisp/logs/migrate.log")) {
		t.Error("migrate.log was written")
	}
}

// wisp migrate from inside the only session there is can't switch its
// terminal away to stop it: the move of its task is refused before its
// run starts, and the task stays where it is.
func TestMigrateFromInsideTheOnlySessionIsRefused(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	feat := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", feat)
	s.Tmux("kill-session", "-t", "=keep:") // the sandbox's own: feat's is then the only one
	s.Attach("backend/feat")
	out := s.Path("migrate.out")

	s.TypeIn(s.Pane("backend/feat", "terminal"), s.Bin+" migrate --yes >"+out+" 2>&1; echo done >"+out+".done")

	s.WaitFor("wisp migrate to end", func() bool { return testkit.Exists(out + ".done") })
	want := "wisp: couldn't switch away from backend/feat to move it (no other tmux session to switch to); run wisp migrate from outside it\n"
	if b, err := os.ReadFile(out); err != nil || !strings.HasSuffix(string(b), want) {
		t.Errorf("wisp migrate said (%v):\n%s\nwant it to end with %q", err, b, want)
	}
	if got := s.query("SELECT count(*) FROM workflow_run WHERE workflow = 'migrate'"); got != "0" {
		t.Errorf("%s migrate runs, want none", got)
	}
	if !testkit.Exists(feat) || !s.HasRecord(feat) || !s.HasSession("backend/feat") {
		t.Error("feat moved, or its session stopped")
	}
}

// A migrate run whose undo can't finish, as when its old place is taken
// again, parks again, and wisp migrate --yes skips its task, naming the
// run, and moves nothing of it.
func TestMigrateSkipsATaskWhoseUndoDoesntFinish(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.killMigrateAt("move", "--name", "backend/feat=feat-b")
	s.query("UPDATE workflow_run SET state = 'undoing', undo = 1, cancel = 1 WHERE workflow = 'migrate'")
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate'")
	if err := os.MkdirAll(old, 0o755); err != nil { // the old place, taken again
		t.Fatal(err)
	}

	stdout, stderr, code := s.WispSplit("migrate --yes", s.Home, nil, "", "migrate", "--yes", "--name", "backend/feat=feat-c")

	if code != 0 {
		t.Fatalf("exit %d:\n%s\n%s", code, stdout, stderr)
	}
	if skip := "  backend/feat: its migrate run " + id + " is being undone, and the undo didn't finish: wisp workflow show " + id + "\n"; !strings.Contains(stdout, skip) {
		t.Errorf("wisp migrate didn't skip the task with %q:\n%s", skip, stdout)
	}
	if got := s.query("SELECT group_concat(state, ' ') FROM workflow_run WHERE workflow = 'migrate'"); got != "parked" {
		t.Errorf("the migrate runs are %q, want the one parked again, and no other", got)
	}
	if !testkit.Exists(s.Path("worktrees/feat-b/backend")) || testkit.Exists(s.Path("worktrees/feat-c")) {
		t.Error("the task moved")
	}
}

// A step that fails is said on its own line, and once every step has run,
// migrate says to run it again and exits 1, with nothing more.
func TestMigrateWithAFailedStepFailsQuietly(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	os.RemoveAll(s.Path("src/backend/.git/worktrees/feat")) // git can't follow the move: the step fails

	stdout, stderr, code := s.WispSplit("migrate --yes", s.Home, nil, "", "migrate", "--yes")

	if code != 1 {
		t.Errorf("exit %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if len(lines) != 2 ||
		!strings.HasPrefix(lines[0], "wisp: backend/feat: ") || !strings.Contains(lines[0], "can't find the backend repo") ||
		lines[1] != "wisp: run wisp migrate again to finish what failed" {
		t.Errorf("stderr:\n%s\nwant the step's failure, then only: wisp: run wisp migrate again to finish what failed", stderr)
	}
	if !testkit.Exists(old) || !s.HasRecord(old) {
		t.Error("the worktree or its record moved")
	}
}
