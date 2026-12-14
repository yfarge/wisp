package command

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
	eventlog "wisp/lib/domain-platform-events/log"
	repopkg "wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// migrateSandbox is a sandbox whose config has an old root, old/, beside
// the tasks folder, worktrees/.
func migrateSandbox(t *testing.T, config string) *sandbox {
	t.Helper()
	s := newSandbox(t, "")
	if config == "" {
		config = "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"
	}
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\nworktree_dir = %q\n", s.path("worktrees"), s.path("old"))+config)
	return s
}

func (s *sandbox) store() *sqlite.Store {
	s.t.Helper()
	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		s.t.Fatal(err)
	}
	return st
}

// oldLone makes a lone worktree in the old layout, old/<repo>/<name> on
// branch name, recorded as the old wisp made it: its own task, named
// repo/name.
func (s *sandbox) oldLone(repo, name string) string {
	s.t.Helper()
	path := s.path("old/" + repo + "/" + name)
	s.run(s.path("src/"+repo), "git", "worktree", "add", "-q", "-b", name, path)
	st := s.store()
	defer st.Close()
	w := &task.Worktree{Name: name, Repo: repopkg.Of(context.Background(), path), RepoName: repo, Path: path, CreatedAt: time.Now().UTC()}
	if err := saveOldLayout(st)(w); err != nil {
		s.t.Fatal(err)
	}
	return path
}

// oldSession starts a task's session as the old wisp did: windows named
// without a repo, tagged with the task's id.
func (s *sandbox) oldSession(name, dir string, windows ...string) {
	s.t.Helper()
	st := s.store()
	t, err := task.FindTask(st, name)
	st.Close()
	if err != nil {
		s.t.Fatal(err)
	}
	if len(windows) == 0 {
		windows = []string{"terminal"}
	}
	s.tmux("new-session", "-d", "-s", name, "-n", windows[0], "-c", dir)
	for _, w := range windows[1:] {
		s.tmux("new-window", "-d", "-t", "="+name+":", "-n", w, "-c", dir)
	}
	s.tmux("set-option", "-t", "="+name+":", "@ws_session", string(t.ID))
}

func (s *sandbox) migrate(args ...string) string {
	s.t.Helper()
	out, err := s.wisp(s.home, append([]string{"migrate"}, args...)...)
	if err != nil {
		s.t.Fatalf("wisp migrate %v: %v\n%s", args, err, out)
	}
	return out
}

// gitWorktrees is what git lists for a repo's worktrees.
func (s *sandbox) gitWorktrees(repo string) string {
	s.t.Helper()
	return s.run(s.path("src/"+repo), "git", "worktree", "list", "--porcelain")
}

func TestMigrateWithoutYesOnlyPrintsThePlan(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")

	out := s.migrate()
	if !strings.Contains(out, "backend/feat") || !strings.Contains(out, s.path("worktrees/feat/backend")) || !strings.Contains(out, "--yes") {
		t.Errorf("the plan doesn't say what moves where, or how to run it:\n%s", out)
	}
	if !exists(old) || exists(s.path("worktrees/feat")) || !s.hasRecord(old) {
		t.Error("wisp migrate without --yes moved something")
	}
}

func TestMigrateMovesALoneWorktreeIntoATask(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.write("old/backend/feat/work.txt", "uncommitted")
	s.oldSession("backend/feat", old)

	out := s.migrate("--yes")

	wt := s.path("worktrees/feat/backend")
	if exists(old) || !exists(filepath.Join(wt, "work.txt")) {
		t.Fatalf("the worktree didn't move to %s:\n%s", wt, out)
	}
	if !s.hasRecord(wt) || s.hasRecord(old) {
		t.Errorf("the record wasn't moved to %s: %+v", wt, s.listAll())
	}
	if list := s.gitWorktrees("backend"); !strings.Contains(list, "worktree "+wt+"\n") || strings.Contains(list, old) || strings.Contains(list, "prunable") {
		t.Errorf("git doesn't follow the move:\n%s", list)
	}
	if b := s.run(wt, "git", "branch", "--show-current"); b != "feat" {
		t.Errorf("the worktree is on %q, want feat", b)
	}
	if s.hasSession("backend/feat") || !s.hasSession("feat") {
		t.Fatalf("the session wasn't rebuilt as feat:\n%s", s.tmux("list-sessions"))
	}
	if got := s.windowsOf("feat"); got["backend:terminal"] != wt {
		t.Errorf("feat's windows = %v, want backend:terminal in %s", got, wt)
	}
	if !exists(s.path("worktrees/feat/.claude/settings.json")) {
		t.Error("the task's settings weren't written")
	}
	if got := s.events(eventlog.Migrated, "feat", ""); len(got) != 1 {
		t.Errorf("migrated events = %+v, want one", got)
	}
	if exists(s.path("old/backend")) {
		t.Error("the old repo folder, now empty, is still there")
	}
	if !strings.Contains(out, "worktree_dir") {
		t.Errorf("wisp migrate doesn't say to delete worktree_dir:\n%s", out)
	}
	if !strings.Contains(out, "mise trust") {
		t.Errorf("wisp migrate doesn't say moved worktrees may need mise trust again:\n%s", out)
	}
	// It's a task now: commands that change tasks take it.
	if out, err := s.wisp(s.home, "archive", "feat"); err != nil {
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
	s.t.Helper()
	folder := s.path("old/" + name)
	st := s.store()
	defer st.Close()
	for _, r := range repos {
		path := filepath.Join(folder, r)
		s.run(s.path("src/"+r), "git", "worktree", "add", "-q", "-b", name, path)
		w := &task.Worktree{Name: name, Repo: repopkg.Of(context.Background(), path), RepoName: r, Path: path, CreatedAt: time.Now().UTC()}
		if err := recordAdd(st, w, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
			s.t.Fatal(err)
		}
	}
	return folder
}

func TestMigrateMovesATaskFolder(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	s.repo("frontend")
	old := s.oldTask("ENG-2", "backend", "frontend")
	s.write("old/ENG-2/notes.md", "mine")

	s.migrate("--yes")

	folder := s.path("worktrees/ENG-2")
	if exists(old) || !exists(filepath.Join(folder, "notes.md")) {
		t.Fatalf("%s didn't move to %s", old, folder)
	}
	for _, r := range []string{"backend", "frontend"} {
		wt := filepath.Join(folder, r)
		if !s.hasRecord(wt) {
			t.Errorf("no record at %s: %+v", wt, s.listAll())
		}
		if list := s.gitWorktrees(r); !strings.Contains(list, "worktree "+wt+"\n") || strings.Contains(list, old) {
			t.Errorf("git doesn't follow %s's move:\n%s", r, list)
		}
	}
	if !exists(filepath.Join(folder, ".claude", "settings.json")) {
		t.Error("the task's settings weren't written")
	}
	if got := s.events(eventlog.Migrated, "ENG-2", ""); len(got) != 1 {
		t.Errorf("migrated events = %+v, want one", got)
	}
}

// fakeClaude is a config whose agent window runs a script standing in for
// Claude: it appends its folder and arguments to <home>/argv, and waits.
func (s *sandbox) fakeClaude() string {
	s.write("bin/fakeagent", "#!/bin/sh\nprintf '%s %s\\n' \"$PWD\" \"$*\" >> "+s.path("argv")+"\nsleep 600\n")
	if err := os.Chmod(s.path("bin/fakeagent"), 0o755); err != nil {
		s.t.Fatal(err)
	}
	return "[restore]\nallow = [\"fakeagent\"]\n" +
		"[[windows]]\nname = \"agent\"\ncommand = " + `"` + s.path("bin/fakeagent") + `"` + "\n" +
		"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"
}

func TestMigrateResumesAgentsInTheirConversations(t *testing.T) {
	s := migrateSandbox(t, "")
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\nworktree_dir = %q\n", s.path("worktrees"), s.path("old"))+s.fakeClaude())
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old, "agent", "terminal")

	// The agent pane, with Claude's record of its conversation, kept in
	// the project folder Claude names after the folder it ran in.
	projects := s.path(".claude/projects")
	transcript := filepath.Join(projects, claudeh.ProjectFolderName(old), "abc.jsonl")
	s.write(strings.TrimPrefix(transcript, s.home+"/"), "{}\n")
	tmuxPane := s.pane("backend/feat", "agent")
	s.tmux("set-option", "-p", "-t", tmuxPane, "@ws_pane", fakePane(1))
	st := s.store()
	tk, _ := task.FindTask(st, "backend/feat")
	if err := pane.Register(st, pane.Pane{ID: pane.ID(fakePane(1)), SessionID: tk.ID.Qid(), TmuxPane: tmuxPane}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(st, pane.ID(fakePane(1)), tk.ID.Qid(), "claude", agent.SourceStartup, ""); err != nil {
		t.Fatal(err)
	}
	if err := agent.SetResume(st, pane.ID(fakePane(1)), agent.Resume{Command: []string{s.path("bin/fakeagent"), "--resume", "abc"}, Cwd: old}); err != nil {
		t.Fatal(err)
	}
	if err := conversation.New(st, pane.ID(fakePane(1)), agent.Info{SessionID: "abc", TranscriptPath: transcript}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	s.migrate("--yes")

	folder := s.path("worktrees/feat")
	link := filepath.Join(projects, claudeh.ProjectFolderName(folder))
	if got, err := os.Readlink(link); err != nil || got != claudeh.ProjectFolderName(old) {
		t.Errorf("%s links to %q (%v), want %s", link, got, err, claudeh.ProjectFolderName(old))
	}
	s.waitFor("the agent to resume", func() bool { return strings.Contains(s.argv(), "--resume abc") })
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
	s.t.Helper()
	s.stopWispd()
	st := s.store()
	defer st.Close()
	for _, q := range append([]string{
		"ALTER TABLE task ADD COLUMN migrate_rebuild INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE task ADD COLUMN migrate_finish INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE task ADD COLUMN migrate_name TEXT",
		"DELETE FROM migration WHERE id = 20",
	}, sets...) {
		if _, err := st.DB.Exec(q); err != nil {
			s.t.Fatalf("%s: %v", q, err)
		}
	}
}

// converted checks that migration 20 converted the progress columns: it
// kept wisp-before-20.db, and made a migrate run, which has its task's
// display id (finding 31), and which wisp migrate finished.
func (s *sandbox) converted() {
	s.t.Helper()
	if !exists(s.path("state/wisp/backups/wisp-before-20.db")) {
		s.t.Error("migration 20 kept no wisp-before-20.db")
	}
	got := s.query("SELECT group_concat(r.state) FROM workflow_run r JOIN task t ON t.id = r.task_id WHERE r.display_id = t.display_id")
	if got != "completed" {
		s.t.Errorf("the converted runs are %q, want one, completed", got)
	}
}

// pauseMigrate is the failpoint that pauses wisp migrate's run after this
// step.
func pauseMigrate(step string) string { return "WISP_FAIL_ACTIVITY=migrate/" + step + "=pause" }

// killMigrateAt runs wisp migrate --yes until its run has done step, then
// kills it (SIGKILL, by the pid this test started), as a crash would: the
// run is left with an owner that no longer runs.
func (s *sandbox) killMigrateAt(step string) {
	s.t.Helper()
	w := s.start([]string{pauseMigrate(step)}, "migrate", "--yes")
	pause := s.waitForPause()
	w.signal(syscall.SIGKILL)
	w.wait()
	os.Remove(pause)
	if got := s.query("SELECT state || ' ' || (SELECT name FROM workflow_activity a WHERE a.run_id = r.id AND a.state = 'started') FROM workflow_run r WHERE workflow = 'migrate'"); got != "running "+step {
		s.t.Fatalf("the killed migrate's run is %q, want running at %s", got, step)
	}
}

// A Ctrl-C while wisp migrate moves its first task undoes that task's
// run (its folder goes back, git is told, its session starts again) and
// stops the migrate there: the second task waits for the next run.
func TestMigrateCtrlCUndoesTheTaskInHandAndStops(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	feat := s.oldLone("backend", "feat")
	other := s.oldLone("backend", "other")
	s.oldSession("backend/feat", feat)
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}

	w := s.start([]string{pauseMigrate("move")}, "migrate", "--yes")
	pause := s.waitForPause()
	w.signal(os.Interrupt) // wisp's own pid
	os.Remove(pause)
	out, code := w.wait()

	if code != 1 || !strings.Contains(out, "wisp: stopped; run wisp migrate again to move the rest") {
		t.Errorf("exit %d, want 1 saying it stopped:\n%s", code, out)
	}
	if !exists(feat) || !s.hasRecord(feat) || exists(s.path("worktrees/feat")) {
		t.Errorf("feat isn't back where it was:\n%s", out)
	}
	if list := s.gitWorktrees("backend"); !strings.Contains(list, "worktree "+feat+"\n") || strings.Contains(list, "prunable") {
		t.Errorf("git doesn't have feat at its old place:\n%s", list)
	}
	if !s.hasSession("backend/feat") {
		t.Errorf("feat's session isn't running again:\n%s", s.tmux("list-sessions"))
	}
	if got := s.query("SELECT group_concat(task || ' ' || state) FROM workflow_run WHERE workflow = 'migrate'"); got != "backend/feat cancelled" {
		t.Errorf("the migrate runs are %q, want feat's alone, cancelled", got)
	}
	if !exists(other) || !s.hasRecord(other) {
		t.Error("other moved")
	}
}

// A hang-up while wisp migrate moves a task lets its run go, unfinished
// and owned by nobody, and stops the migrate: the next wisp migrate
// finishes the run, under the name it started with.
func TestMigrateHangUpLeavesTheRunForTheNextMigrate(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	feat := s.oldLone("backend", "feat")
	other := s.oldLone("backend", "other")

	w := s.start([]string{pauseMigrate("move")}, "migrate", "--yes", "--name", "backend/feat=feat-b")
	pause := s.waitForPause()
	w.signal(syscall.SIGHUP) // wisp's own pid
	os.Remove(pause)
	out, code := w.wait()

	if code != 1 || !strings.Contains(out, "wisp: stopped; run wisp migrate again to move the rest") {
		t.Errorf("exit %d, want 1 saying it stopped:\n%s", code, out)
	}
	if got := s.query("SELECT state || ' ' || ifnull(owner_pid, 'none') FROM workflow_run WHERE workflow = 'migrate'"); got != "running none" {
		t.Fatalf("the run is %q, want running with no owner", got)
	}
	if !exists(other) {
		t.Error("other moved")
	}

	again := s.migrate("--yes")

	if wt := s.path("worktrees/feat-b/backend"); !s.hasRecord(wt) || exists(feat) {
		t.Errorf("feat wasn't moved as feat-b:\n%s", again)
	}
	if !s.hasRecord(s.path("worktrees/other/backend")) {
		t.Errorf("other wasn't moved:\n%s", again)
	}
	if got := s.query("SELECT group_concat(state) FROM workflow_run WHERE workflow = 'migrate' AND ended_at IS NULL"); got != "" {
		t.Errorf("a migrate run is still %s", got)
	}
}

// migratedOnce checks that wisp migrate finished its run, recorded the
// move once, and that running it again finds nothing.
func (s *sandbox) migratedOnce(task string) {
	s.t.Helper()
	if got := s.query("SELECT group_concat(state) FROM workflow_run WHERE workflow = 'migrate' AND ended_at IS NULL"); got != "" {
		s.t.Errorf("a migrate run is still %s", got)
	}
	if got := s.events(eventlog.Migrated, task, ""); len(got) != 1 {
		s.t.Errorf("migrated events = %d, want one", len(got))
	}
	if again := s.migrate("--yes"); !strings.Contains(again, "nothing to migrate") {
		s.t.Errorf("a run after it finished:\n%s", again)
	}
}

// A move cut short after the folder moved, before git and the records
// followed: the next wisp migrate finishes it. Cut short by an old build
// (its progress converted by migration 20), by a crash during the run, or
// with no progress recorded at all.
func TestMigrateFinishesAMoveInterruptedAfterTheRename(t *testing.T) {
	for _, how := range []string{"converted", "killed", "unrecorded"} {
		t.Run(how, func(t *testing.T) {
			s := migrateSandbox(t, "")
			s.repo("backend")
			old := s.oldLone("backend", "feat")
			wt := s.path("worktrees/feat/backend")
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
			if exists(old) || !exists(wt) {
				t.Fatalf("the folder isn't at %s alone before the next migrate", wt)
			}

			out := s.migrate("--yes")

			if !s.hasRecord(wt) || s.hasRecord(old) {
				t.Errorf("the record wasn't moved to %s:\n%s", wt, out)
			}
			if list := s.gitWorktrees("backend"); !strings.Contains(list, "worktree "+wt+"\n") || strings.Contains(list, "prunable") {
				t.Errorf("git wasn't repaired:\n%s", list)
			}
			if b := s.run(wt, "git", "branch", "--show-current"); b != "feat" {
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
// worktree's own is used), or by a crash during the run.
func TestMigrateRebuildsASessionItStoppedBeforeTheInterruption(t *testing.T) {
	for _, how := range []string{"converted", "killed"} {
		t.Run(how, func(t *testing.T) {
			s := migrateSandbox(t, "")
			s.repo("backend")
			old := s.oldLone("backend", "feat")
			s.oldSession("backend/feat", old)
			if out, err := s.wisp(s.home, "snapshot"); err != nil {
				t.Fatalf("wisp snapshot: %v\n%s", err, out)
			}
			switch how {
			case "killed":
				s.killMigrateAt("stop")
			default:
				s.tmux("kill-session", "-t", "=backend/feat:")
				s.at19(`UPDATE task SET migrate_rebuild = 1 WHERE name = 'backend/feat'`)
			}
			if s.hasSession("backend/feat") {
				t.Fatal("the session runs before the next migrate")
			}

			s.migrate("--yes")

			if !s.hasRecord(s.path("worktrees/feat/backend")) {
				t.Fatal("feat wasn't moved")
			}
			if !s.hasSession("feat") {
				t.Errorf("the session migrate stopped wasn't started again:\n%s", s.tmux("list-sessions"))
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
// converts, or by a crash during the run.
func TestMigrateFinishesATaskWhoseRecordsMovedBeforeTheInterruption(t *testing.T) {
	for _, how := range []string{"converted", "killed"} {
		t.Run(how, func(t *testing.T) {
			s := migrateSandbox(t, "")
			s.repo("backend")
			old := s.oldLone("backend", "feat")
			s.oldSession("backend/feat", old)
			folder := s.path("worktrees/feat")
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
				s.sql("DELETE FROM workflow_run")
				s.at19(`UPDATE task SET migrate_rebuild = 1, migrate_finish = 1, migrate_name = 'feat' WHERE name = 'feat'`)
				if exists(settings) {
					t.Fatal("the settings are there before the next migrate")
				}
			}
			if s.hasSession("feat") || s.hasSession("backend/feat") || !s.hasRecord(s.path("worktrees/feat/backend")) {
				t.Fatalf("before the next migrate, the session runs or the record didn't move:\n%s", s.tmux("list-sessions"))
			}

			s.migrate("--yes")

			if !s.hasSession("feat") {
				t.Errorf("the session wasn't started again:\n%s", s.tmux("list-sessions"))
			}
			if !exists(settings) {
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
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.at19(`UPDATE task SET migrate_name = 'feat-b' WHERE name = 'backend/feat'`)

	_, stderr, code := s.wispSplit("migrate --name", s.home, nil, "", "migrate", "--yes", "--name", "backend/feat=feat-c")

	if code != 1 || !strings.Contains(stderr, "feat-b") || !strings.Contains(stderr, "feat-c") {
		t.Errorf("exit %d, want 1 with a conflict naming feat-b and feat-c:\n%s", code, stderr)
	}
	if !exists(old) || !s.hasRecord(old) || exists(s.path("worktrees/feat-c")) || exists(s.path("worktrees/feat-b")) {
		t.Error("it moved the worktree")
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'migrate'"); got != "parked" {
		t.Errorf("the converted run is %q, want it left parked", got)
	}
}

// A migrate run cancelled partway through its undo, cut short or parked
// there, is finished by the next wisp migrate first, saying so in one
// line: its undo puts the task back, and the task then moves in a fresh
// run, under any name, as the name the undone run recorded is gone with
// it.
func TestMigrateFinishesAnUndoUnderWayFirst(t *testing.T) {
	for _, how := range []string{"cut short", "parked"} {
		t.Run(how, func(t *testing.T) {
			s := migrateSandbox(t, "")
			s.repo("backend")
			old := s.oldLone("backend", "feat")
			w := s.start([]string{pauseMigrate("move")}, "migrate", "--yes", "--name", "backend/feat=feat-b")
			pause := s.waitForPause()
			w.signal(syscall.SIGKILL)
			w.wait()
			os.Remove(pause)
			// Cancelled, then cut short or parked before its undo of move.
			undoing := "UPDATE workflow_run SET state = 'undoing', undo = 1, cancel = 1 WHERE workflow = 'migrate'"
			if how == "parked" {
				undoing = `UPDATE workflow_run SET state = 'parked', undo = 1, cancel = 1, owner_pid = NULL, owner_started = NULL,
					parked_seq = (SELECT seq FROM workflow_activity a WHERE a.run_id = workflow_run.id AND a.name = 'move'),
					reason = 'stopped while undoing' WHERE workflow = 'migrate'`
			}
			s.query(undoing)
			id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate'")
			if exists(old) {
				t.Fatal("the killed migrate didn't move feat")
			}

			stdout, stderr, code := s.wispSplit("migrate --yes", s.home, nil, "", "migrate", "--yes", "--name", "backend/feat=feat-c")

			if code != 0 {
				t.Fatalf("exit %d:\n%s\n%s", code, stdout, stderr)
			}
			line := "wisp: finishing the undo of the migrate of backend/feat first (run " + id + ")\n"
			if n := strings.Count(stderr, line); n != 1 {
				t.Errorf("stderr says %d times %q, want once:\n%s", n, line, stderr)
			}
			if got := s.query("SELECT group_concat(state, ' ') FROM (SELECT state FROM workflow_run WHERE workflow = 'migrate' ORDER BY started_at)"); got != "cancelled completed" {
				t.Errorf("the migrate runs are %q, want the undone one cancelled, then a fresh one completed", got)
			}
			if wt := s.path("worktrees/feat-c/backend"); !s.hasRecord(wt) || exists(old) || exists(s.path("worktrees/feat-b")) {
				t.Errorf("feat wasn't moved as feat-c:\n%s\n%s", stdout, stderr)
			}
		})
	}
}

// A converted run resumed by wisp workflow resume runs in a wisp _run
// child, with the resuming process's whole environment, as it stored none
// (finding 16): its session is rebuilt on the sandbox's tmux server. The
// child waits for the migrate lock, as a wisp migrate would hold it, and
// says so.
func TestAConvertedMigrateResumesWithTheResumersEnvironmentOnceTheLockIsFree(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	s.tmux("kill-session", "-t", "=backend/feat:")
	s.at19(`UPDATE task SET migrate_rebuild = 1, migrate_name = 'feat' WHERE name = 'backend/feat'`)
	if out, err := s.wisp(s.home, "workflow", "list"); err != nil { // migration 20 runs here
		t.Fatalf("wisp workflow list: %v\n%s", err, out)
	}
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate'")
	if got := s.query("SELECT env IS NULL FROM workflow_run WHERE display_id = '" + id + "'"); got != "1" {
		t.Fatalf("the converted run's env is stored (%s), want none", got)
	}
	lock := s.holdMigrateLock()

	w := s.start(nil, "workflow", "resume", id)
	w.waitForLine("wisp: waiting for wisp migrate")
	if got := s.query("SELECT state FROM workflow_run WHERE display_id = '" + id + "'"); got == "completed" || exists(s.path("worktrees/feat")) {
		t.Fatalf("the run went on while wisp migrate's lock was held: %s", got)
	}
	lock.Close()
	out, code := w.wait()
	if code != 0 {
		t.Fatalf("wisp workflow resume exited %d:\n%s", code, out)
	}
	if !strings.Contains(out, "wisp: waiting for wisp migrate\n") {
		t.Errorf("wisp workflow resume didn't say it waits for wisp migrate:\n%s", out)
	}

	if got := s.query("SELECT state FROM workflow_run WHERE display_id = '" + id + "'"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
	if !s.hasRecord(s.path("worktrees/feat/backend")) || !s.hasSession("feat") {
		t.Errorf("feat wasn't moved, or its session wasn't started again on the sandbox's server:\n%s", s.tmux("list-sessions"))
	}
}

// wisp workflow cancel of a migrate run takes the migrate lock, as its
// undo moves the task's folder back: it waits for a running wisp migrate,
// says so, and then undoes the run.
func TestCancellingAMigrateRunWaitsForTheMigrateLock(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.at19(`UPDATE task SET migrate_name = 'feat-b' WHERE name = 'backend/feat'`)
	if out, err := s.wisp(s.home, "workflow", "list"); err != nil { // migration 20 runs here
		t.Fatalf("wisp workflow list: %v\n%s", err, out)
	}
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate'")
	lock := s.holdMigrateLock()

	w := s.start(nil, "workflow", "cancel", id)
	w.waitForLine("wisp: waiting for wisp migrate")
	if got := s.query("SELECT state FROM workflow_run WHERE display_id = '" + id + "'"); got != "parked" {
		t.Fatalf("the run is %q while wisp migrate's lock was held, want still parked", got)
	}
	lock.Close()
	if out, code := w.wait(); code != 0 {
		t.Fatalf("wisp workflow cancel exited %d:\n%s", code, out)
	}

	if got := s.query("SELECT state FROM workflow_run WHERE display_id = '" + id + "'"); got != "cancelled" {
		t.Errorf("the run is %q, want cancelled", got)
	}
	if !exists(old) || !s.hasRecord(old) {
		t.Error("the task isn't where it was")
	}
}

// holdMigrateLock takes wisp migrate's lock in the sandbox, as a running
// wisp migrate holds it, until the file is closed.
func (s *sandbox) holdMigrateLock() *os.File {
	s.t.Helper()
	if err := os.MkdirAll(s.path("state/wisp"), 0o700); err != nil {
		s.t.Fatal(err)
	}
	f, err := os.OpenFile(s.path("state/wisp/migrate.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { f.Close() })
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		s.t.Fatal(err)
	}
	return f
}

func TestMigrateStopsOnTwoLoneWorktreesWithOneName(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	s.repo("frontend")
	b := s.oldLone("backend", "feat")
	f := s.oldLone("frontend", "feat")

	out := s.migrate("--yes")

	if !strings.Contains(out, "two worktrees called feat (in backend, frontend) would become one task: rename one first; rerun with --name backend/feat=feat-backend") {
		t.Errorf("wisp migrate doesn't say why it stopped:\n%s", out)
	}
	for _, p := range []string{b, f} {
		if !exists(p) || !s.hasRecord(p) {
			t.Errorf("%s or its record moved", p)
		}
	}
	if exists(s.path("worktrees/feat")) {
		t.Error("a task feat was made")
	}
	if strings.Contains(out, "delete worktree_dir") {
		t.Errorf("wisp migrate says to delete worktree_dir with worktrees left in it:\n%s", out)
	}
}

func TestMigrateIsRefusedForAgents(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")

	for _, args := range [][]string{{"migrate"}, {"migrate", "--yes"}} {
		out, err := s.asAgent(s.home, args...)
		if err == nil || !strings.Contains(out, "agents can't") || !strings.Contains(out, "ask the user") {
			t.Errorf("an agent's wisp %v: err = %v, want a refusal\n%s", args, err, out)
		}
	}
	if !exists(old) || !s.hasRecord(old) {
		t.Error("an agent's wisp migrate moved the worktree")
	}
}

func TestMigrateMovesTheOldTrashAndListsWhatItDoesntManage(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	s.oldLone("backend", "feat")
	s.write("old/.trash/backend-gone-20260101-000000/file", "x")
	s.write("old/notes.txt", "mine")
	s.write("old/backend/stray/file", "mine")

	out := s.migrate("--yes")

	if exists(s.path("old/.trash/backend-gone-20260101-000000")) {
		t.Error("the old trash's entry is still there")
	}
	for _, p := range []string{"old/notes.txt", "old/backend/stray"} {
		if !exists(s.path(p)) {
			t.Errorf("%s went", p)
		}
		if !strings.Contains(out, s.path(p)) {
			t.Errorf("wisp migrate doesn't list %s, which it doesn't manage:\n%s", p, out)
		}
	}
}

func TestMigrateRunFromInsideATaskMovesItLast(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	feat := s.oldLone("backend", "feat")
	other := s.oldLone("backend", "other")
	s.oldSession("backend/feat", feat)
	s.attach("backend/feat")
	out := s.path("migrate.out")

	// Written by wisp itself, which has exited before its detached run
	// can take the migrate lock and stop the session it ran in.
	s.typeIn(s.pane("backend/feat", "terminal"), s.bin+" migrate --yes >"+out+" 2>&1")

	s.waitFor("other to move", func() bool { return s.hasRecord(s.path("worktrees/other/backend")) && !exists(other) })
	s.waitFor("feat to move", func() bool { return s.hasRecord(s.path("worktrees/feat/backend")) })
	s.waitFor("feat's session to start again", func() bool { return s.hasSession("feat") })
	s.waitFor("the terminal to come back to feat", func() bool {
		out, _ := s.try(s.home, "tmux", "-L", s.sock, "list-clients", "-F", "#{client_session}")
		return out == "feat"
	})
	s.waitForDetached()
	if exists(feat) {
		t.Error("feat's old folder is still there")
	}
	// The run of feat went on in a detached wisp _run, which logs to
	// runs.log (Decision 26).
	runsLog := s.path("state/wisp/logs/runs.log")
	if b, err := os.ReadFile(out); err != nil || !strings.Contains(string(b), "wisp: moving backend/feat in the background; your terminal comes back to it (log: "+runsLog+")") {
		t.Errorf("wisp migrate said (%v):\n%s\nwant the hand-off line naming %s", err, b, runsLog)
	}
	if b, err := os.ReadFile(runsLog); err != nil || !strings.Contains(string(b), "running migrate of backend/feat") {
		t.Errorf("runs.log (%v):\n%s\nwant the run of backend/feat", err, b)
	}
	if exists(s.path("state/wisp/logs/migrate.log")) {
		t.Error("migrate.log was written")
	}
	if got := s.query("SELECT group_concat(state) FROM workflow_run WHERE workflow = 'migrate' AND task = 'backend/feat'"); got != "completed" {
		t.Errorf("feat's run is %q, want completed", got)
	}
}

// A migrate run whose undo can't finish, as when its old place is taken
// again, parks again, and wisp migrate --yes skips its task, naming the
// run, and moves nothing of it.
func TestMigrateSkipsATaskWhoseUndoDoesntFinish(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	w := s.start([]string{pauseMigrate("move")}, "migrate", "--yes", "--name", "backend/feat=feat-b")
	pause := s.waitForPause()
	w.signal(syscall.SIGKILL)
	w.wait()
	os.Remove(pause)
	s.query("UPDATE workflow_run SET state = 'undoing', undo = 1, cancel = 1 WHERE workflow = 'migrate'")
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate'")
	if err := os.MkdirAll(old, 0o755); err != nil { // the old place, taken again
		t.Fatal(err)
	}

	stdout, stderr, code := s.wispSplit("migrate --yes", s.home, nil, "", "migrate", "--yes", "--name", "backend/feat=feat-c")

	if code != 0 {
		t.Fatalf("exit %d:\n%s\n%s", code, stdout, stderr)
	}
	if skip := "  backend/feat: its migrate run " + id + " is being undone, and the undo didn't finish: wisp workflow show " + id + "\n"; !strings.Contains(stdout, skip) {
		t.Errorf("wisp migrate didn't skip the task with %q:\n%s", skip, stdout)
	}
	if got := s.query("SELECT group_concat(state, ' ') FROM workflow_run WHERE workflow = 'migrate'"); got != "parked" {
		t.Errorf("the migrate runs are %q, want the one parked again, and no other", got)
	}
	if !exists(s.path("worktrees/feat-b/backend")) || exists(s.path("worktrees/feat-c")) {
		t.Error("the task moved")
	}
}
