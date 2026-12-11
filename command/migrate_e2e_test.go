package command

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation"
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
	w := &task.Worktree{Name: name, Repo: repopkg.Of(path), RepoName: repo, Path: path, CreatedAt: time.Now().UTC()}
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
		w := &task.Worktree{Name: name, Repo: repopkg.Of(path), RepoName: r, Path: path, CreatedAt: time.Now().UTC()}
		if err := addRecords(st, w, folder, actor.Actor{Kind: actor.User}); err != nil {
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
	transcript := filepath.Join(projects, claudeFolderName(old), "abc.jsonl")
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
	link := filepath.Join(projects, claudeFolderName(folder))
	if got, err := os.Readlink(link); err != nil || got != claudeFolderName(old) {
		t.Errorf("%s links to %q (%v), want %s", link, got, err, claudeFolderName(old))
	}
	s.waitFor("the agent to resume", func() bool { return strings.Contains(s.argv(), "--resume abc") })
	if got, want := strings.TrimSpace(s.argv()), folder+" --resume abc"; got != want {
		t.Errorf("the agent ran as %q, want %q: at the task folder, in its conversation", got, want)
	}
	if got := s.windowsOf("feat"); got["agent"] == "" || got["backend:terminal"] == "" {
		t.Errorf("feat's windows = %v, want agent and backend:terminal", got)
	}
}

func TestMigrateFinishesAMoveInterruptedAfterTheRename(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	// A run stopped right after moving the folder: git and the record
	// still have the old place.
	wt := s.path("worktrees/feat/backend")
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, wt); err != nil {
		t.Fatal(err)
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
	if got := s.events(eventlog.Migrated, "feat", ""); len(got) != 1 {
		t.Errorf("migrated events = %+v, want one", got)
	}
}

// A run stopped after stopping a session, before moving anything: the
// next run moves it and starts the session again.
func TestMigrateRebuildsASessionItStoppedBeforeTheInterruption(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	s.sql(`UPDATE task SET migrate_rebuild = 1 WHERE name = 'backend/feat'`)
	s.tmux("kill-session", "-t", "=backend/feat:")

	s.migrate("--yes")

	if !s.hasRecord(s.path("worktrees/feat/backend")) {
		t.Fatal("feat wasn't moved")
	}
	if !s.hasSession("feat") {
		t.Errorf("the session migrate stopped wasn't started again:\n%s", s.tmux("list-sessions"))
	}
}

// A run stopped after moving the records, before the task's settings
// and session: the next run finishes them, and records the move once.
func TestMigrateFinishesATaskWhoseRecordsMovedBeforeTheInterruption(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	s.sql(`UPDATE task SET migrate_rebuild = 1 WHERE name = 'backend/feat'`)
	s.tmux("kill-session", "-t", "=backend/feat:")
	folder, wt := s.path("worktrees/feat"), s.path("worktrees/feat/backend")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, wt); err != nil {
		t.Fatal(err)
	}
	s.run(s.path("src/backend"), "git", "worktree", "repair", wt)
	st := s.store()
	tk, _ := task.FindTask(st, "backend/feat")
	m := task.Move{Name: "feat", From: old, To: wt, Folder: folder, Repo: "backend", AgentWindow: func(string) bool { return false }}
	if err := migrateRecords(st, tk.ID, m, eventlog.Event{Kind: eventlog.Migrated, Task: "feat", TaskID: tk.ID.Qid(), Actor: actor.Actor{Kind: actor.User}}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	s.migrate("--yes")

	if !s.hasSession("feat") {
		t.Errorf("the session wasn't started again:\n%s", s.tmux("list-sessions"))
	}
	if !exists(filepath.Join(folder, ".claude", "settings.json")) {
		t.Error("the task's settings weren't written")
	}
	if got := s.events(eventlog.Migrated, "feat", ""); len(got) != 1 {
		t.Errorf("migrated events = %d, want one", len(got))
	}
	if again := s.migrate("--yes"); !strings.Contains(again, "nothing to migrate") {
		t.Errorf("a run after it finished:\n%s", again)
	}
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
		out, err := s.asAgent("", s.home, args...)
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

	s.typeIn(s.pane("backend/feat", "terminal"), s.bin+" migrate --yes")

	s.waitFor("other to move", func() bool { return s.hasRecord(s.path("worktrees/other/backend")) && !exists(other) })
	s.waitFor("feat to move", func() bool { return s.hasRecord(s.path("worktrees/feat/backend")) })
	s.waitFor("feat's session to start again", func() bool { return s.hasSession("feat") })
	s.waitFor("the terminal to come back to feat", func() bool {
		out, _ := s.try(s.home, "tmux", "-L", s.sock, "list-clients", "-F", "#{client_session}")
		return out == "feat"
	})
	if exists(feat) {
		t.Error("feat's old folder is still there")
	}
}
