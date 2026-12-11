package command

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
)

// A task with backend and frontend, made from src/backend.
func taskSandbox(t *testing.T, config string) *sandbox {
	s := newSandbox(t, config)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "ENG-1", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	return s
}

func TestRemovingARepoFromItsOwnWindowInATaskFinishes(t *testing.T) {
	s := taskSandbox(t, "")
	wt := s.path("worktrees/ENG-1/backend")

	s.typeIn(s.pane("ENG-1", "backend:terminal"), s.bin+" remove --force backend") // the repo, from inside the task

	s.waitFor("backend's record to go", func() bool { return !s.hasRecord(wt) })
	s.waitFor("backend's worktree to go", func() bool { return !exists(wt) })
	if !s.hasRecord(s.path("worktrees/ENG-1/frontend")) {
		t.Error("frontend's record went too")
	}
	s.pane("ENG-1", "frontend:terminal")
}

func TestRemovingOneRepoOfATaskLeavesTheOthersServersRunning(t *testing.T) {
	s := taskSandbox(t, "")
	// Port 64002, well away from the blocks of real worktrees.
	s.sql(`INSERT INTO port_block (task_id, number, assigned_at) SELECT id, 4400, '2026-12-01T00:00:00.000000000Z' FROM task WHERE name = 'ENG-1'`)
	// The server listens until its stdin closes, so the test ends it
	// without a signal. Only the goroutine below waits for it.
	server := exec.Command("python3", "-c", `import socket,sys
s=socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", 64002)); s.listen(); print("up", flush=True); sys.stdin.read()`)
	stdin, err := server.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := server.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = server.Wait(); close(exited) }() // the exit status is irrelevant
	t.Cleanup(func() { stdin.Close(); <-exited })
	buf := make([]byte, 3)
	if _, err := stdout.Read(buf); err != nil {
		t.Fatalf("the test server didn't start: %v", err)
	}

	if out, err := s.wisp(s.home, "remove", "--force", "ENG-1/backend"); err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, out)
	}
	select {
	case <-exited:
		t.Error("removing backend stopped a server in the task's port block, which frontend still uses")
	default:
	}
}

func TestAFailedRemoveFromInsideTheSessionIsLoggedAndShown(t *testing.T) {
	s := newSandbox(t, "teardown = [\"echo boom-from-the-hook; exit 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.attach("feat")

	s.typeIn(s.pane("feat", "backend:terminal"), s.bin+" remove --force feat")

	log := s.path("state/wisp/logs/cleanup.log")
	s.waitFor("the hook's output in cleanup.log", func() bool {
		b, _ := exec.Command("cat", log).Output()
		return strings.Contains(string(b), "boom-from-the-hook")
	})
	s.waitFor("tmux to show the failure", func() bool {
		out, _ := s.try(s.home, "tmux", "-L", s.sock, "show-messages")
		return strings.Contains(out, "couldn't remove feat/backend")
	})
	// tmux is told before main.go writes the error, so wait for its line.
	var lines []string
	s.waitFor("the error as cleanup.log's last line", func() bool {
		b, _ := exec.Command("cat", log).Output()
		lines = strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		return strings.HasPrefix(lines[len(lines)-1], "wisp: ")
	})
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasSuffix(l, " removing feat/backend") }) {
		t.Errorf("cleanup.log lacks the worktree's \"<time> removing feat/backend\" line:\n%s", strings.Join(lines, "\n"))
	}
	if !s.hasRecord(s.path("worktrees/feat/backend")) {
		t.Error("the record went, though the hook failed")
	}
}

func TestAMainCheckoutInTheWorktreeDirIsNotAdopted(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	clone := s.path("worktrees/backend/old")
	s.run(s.home, "git", "clone", "-q", s.path("origin/backend.git"), clone)

	if out, err := s.wisp(s.home, "import"); err != nil {
		t.Fatalf("wisp import: %v\n%s", err, out)
	}
	if s.hasRecord(clone) {
		t.Error("wisp adopted a main checkout as a worktree")
	}
}

func TestRemoveRefusesAMainCheckout(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "old", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	// A record from before wisp stopped adopting main checkouts: its
	// folder now holds a whole repository.
	wt := s.path("worktrees/old/backend")
	s.run(s.path("src/backend"), "git", "worktree", "remove", "--force", wt)
	s.run(s.home, "git", "clone", "-q", s.path("origin/backend.git"), wt)
	s.tmux("kill-session", "-t", "=old")

	out, err := s.wisp(s.home, "remove", "--force", "old")
	if err == nil || !strings.Contains(out, "main checkout") {
		t.Errorf("wisp remove: err = %v, want a refusal naming the main checkout\n%s", err, out)
	}
	if !exists(filepath.Join(wt, ".git", "HEAD")) {
		t.Error("the repository went")
	}
}

// A task named like a repo would make <task>/<repo> read either way round.
func TestATaskCantBeNamedLikeARepo(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	s.repo("frontend")
	out, err := s.wisp(s.path("src/backend"), "add", "frontend", "--repos", "backend,frontend", "--no-attach")
	if err == nil || !strings.Contains(out, "repo") {
		t.Errorf("wisp add frontend --repos …: err = %v, want a refusal\n%s", err, out)
	}
}

// A repo already in some task counts too, though it isn't one of the repos
// being added: here backend, added from repo web.
func TestATaskCantBeNamedLikeARepoInAnotherTask(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "web", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add web --repos: %v\n%s", err, out)
	}
	s.repo("web")
	out, err := s.wisp(s.path("src/web"), "add", "backend", "--no-attach")
	if err == nil || !strings.Contains(out, "task") {
		t.Errorf("wisp add backend in repo web: err = %v, want a refusal\n%s", err, out)
	}
	list, _ := s.wisp(s.home, "list", "--all", "--json")
	if n := strings.Count(list, `"`+s.path("worktrees/web/backend")+`"`); n != 1 {
		t.Errorf("worktrees/web/backend has %d records, want 1 (the task's)\n%s", n, list)
	}
}

// Removing a task's last worktree deletes its folder, but never a
// worktree in it that wisp didn't put there.
func TestRemovingATaskFolderKeepsWorktreesThatArentItsOwn(t *testing.T) {
	folder := t.TempDir()
	if err := os.MkdirAll(filepath.Join(folder, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(folder, "backend"), 0o755); err != nil { // emptied by the trash
		t.Fatal(err)
	}
	stray := filepath.Join(folder, "feat")
	if err := os.MkdirAll(stray, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stray, ".git"), []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stray, "work.txt"), []byte("unsaved"), 0o644); err != nil {
		t.Fatal(err)
	}

	removeTaskFolder(folder, nil)
	if !exists(filepath.Join(stray, "work.txt")) {
		t.Fatal("deleted another worktree in the task folder")
	}
	if exists(filepath.Join(folder, ".claude")) || exists(filepath.Join(folder, "backend")) {
		t.Error("left the task's own .claude link or an empty folder")
	}

	plain := t.TempDir()
	if err := os.WriteFile(filepath.Join(plain, "notes.md"), []byte("an agent's notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	removeTaskFolder(plain, nil)
	if exists(plain) {
		t.Error("a task folder holding no worktree stays")
	}
}

func TestATaskCantBeRenamedLikeARepo(t *testing.T) {
	s := taskSandbox(t, "")
	if out, err := s.wisp(s.home, "archive", "ENG-1"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	out, err := s.wisp(s.home, "rename", "ENG-1", "backend")
	if err == nil || !strings.Contains(out, "repo") {
		t.Errorf("wisp rename ENG-1 backend: err = %v, want a refusal\n%s", err, out)
	}
}

// The owner's config shape: a repo's before-worktree-remove hook and
// nothing else. It still runs, as teardown, with the task's display id and
// qid, not ones inherited from where wisp runs, and the remove warns.
func TestAnOldRemoveHookRunsAsTeardown(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	config := s.path(".config/wisp/config.toml")
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[repos.%q.hooks]\nbefore-worktree-remove = [\"echo $WISP_TASK_DISPLAY_ID $WISP_TASK_QID > $HOME/torn-down\"]\n",
		s.path("worktrees"), s.path("origin/backend")))
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	st := s.store()
	var id, displayID string
	if err := st.DB.QueryRow(`SELECT id, display_id FROM task WHERE name = 'feat'`).Scan(&id, &displayID); err != nil {
		t.Fatal(err)
	}
	st.Close()

	cmd := exec.Command(s.bin, "remove", "--force", "feat")
	cmd.Dir = s.home
	cmd.Env = append(append([]string{}, s.env...), "WISP_TASK_DISPLAY_ID=another-task", "WISP_TASK_QID=another-qid")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, stderr.String())
	}
	b, err := os.ReadFile(s.path("torn-down"))
	if err != nil {
		t.Fatalf("the old remove hook didn't run: %v", err)
	}
	if got, want := strings.TrimSpace(string(b)), displayID+" "+id; got != want {
		t.Errorf("teardown saw WISP_TASK_DISPLAY_ID and WISP_TASK_QID = %q, want the task's display id and qid %q", got, want)
	}
	want := "wisp: config: before-worktree-remove is now teardown; move it to teardown = [...] in [repos.\"" + s.path("origin/backend") + "\"], beside setup, in " + config + "\n"
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr doesn't warn with %q:\n%s", want, stderr.String())
	}
}

// With the owner's config shape, wisp rename still runs a repo's
// after-worktree-rename hook, with WISP_OLD_NAME, and doesn't warn about it.
func TestTheRenameHookStillRuns(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[repos.%q.hooks]\nbefore-worktree-remove = [\"true\"]\nafter-worktree-rename = [\"echo $WISP_OLD_NAME $WISP_NAME > $HOME/renamed\"]\n",
		s.path("worktrees"), s.path("origin/backend")))
	for _, args := range [][]string{{"add", "feat", "--no-attach"}, {"archive", "feat"}} {
		if out, err := s.wisp(s.path("src/backend"), args...); err != nil {
			t.Fatalf("wisp %v: %v\n%s", args, err, out)
		}
	}

	out, err := s.wisp(s.home, "rename", "feat", "feat2")
	if err != nil {
		t.Fatalf("wisp rename: %v\n%s", err, out)
	}
	b, err := os.ReadFile(s.path("renamed"))
	if err != nil {
		t.Fatalf("after-worktree-rename didn't run: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(b)); got != "feat feat2" {
		t.Errorf("after-worktree-rename saw %q, want WISP_OLD_NAME feat and WISP_NAME feat2", got)
	}
	if strings.Contains(out, "after-worktree-rename") {
		t.Errorf("rename warns about after-worktree-rename:\n%s", out)
	}
}

// A failed teardown stops the remove: the worktree and its record stay.
func TestAFailedTeardownKeepsTheWorktree(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[repos.%q]\nteardown = [\"false\"]\n",
		s.path("worktrees"), s.path("origin/backend")))
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	wt := s.path("worktrees/feat/backend")

	out, err := s.wisp(s.home, "remove", "--force", "feat")
	if err == nil {
		t.Fatalf("wisp remove succeeded, though teardown failed:\n%s", out)
	}
	if !strings.Contains(out, "teardown command failed (false)") {
		t.Errorf("the remove failed for another reason:\n%s", out)
	}
	if !exists(wt) {
		t.Error("the worktree went, though teardown failed")
	}
	if !s.hasRecord(wt) {
		t.Error("the record went, though teardown failed")
	}
}

// Removing a task runs each repo's teardown once, in its worktree.
func TestRemovingATaskRunsEachTeardownOnce(t *testing.T) {
	s := taskSandbox(t, "teardown = [\"basename $PWD >> $HOME/torn-down\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")

	if out, err := s.wisp(s.home, "remove", "--force", "ENG-1"); err != nil {
		t.Fatalf("wisp remove ENG-1: %v\n%s", err, out)
	}
	b, err := os.ReadFile(s.path("torn-down"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(b))
	sort.Strings(lines)
	if got := strings.Join(lines, " "); got != "backend frontend" {
		t.Errorf("teardown ran in %q, want backend and frontend once each", got)
	}
}

// The config's warnings print once for a remove, however many worktrees
// the task has.
func TestRemovingATaskWarnsAboutTheConfigOnce(t *testing.T) {
	s := taskSandbox(t, "[hooks]\nbefore-worktree-remove = [\"true\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")

	out, err := s.wisp(s.home, "remove", "--force", "ENG-1")
	if err != nil {
		t.Fatalf("wisp remove ENG-1: %v\n%s", err, out)
	}
	if n := strings.Count(out, "wisp: config: before-worktree-remove is now teardown"); n != 1 {
		t.Errorf("the warning printed %d times, want once:\n%s", n, out)
	}
}

// goneWorktree makes backend/feat and then deletes its worktree folder by
// hand, as prune's "worktree gone" finds it.
func goneWorktree(t *testing.T) *sandbox {
	// The base, so remove can tell the branch is merged.
	s := newSandbox(t, "default_base_ref = \"main\"\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.tmux("kill-session", "-t", "=feat:")
	os.RemoveAll(s.path("worktrees/feat/backend"))
	return s
}

// Run from the repo, remove finds it though the worktree is gone: git
// forgets the worktree and the merged branch is deleted.
func TestRemoveDeletesTheBranchOfAWorktreeDeletedByHand(t *testing.T) {
	s := goneWorktree(t)
	src := s.path("src/backend")

	out, err := s.wisp(src, "remove", "--delete-branch", "feat")
	if err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, out)
	}
	if b := s.run(src, "git", "branch", "--list", "feat"); b != "" {
		t.Errorf("kept branch feat, though it's merged\n%s", out)
	}
	if list := s.run(src, "git", "worktree", "list"); strings.Contains(list, "feat") {
		t.Errorf("git still lists the gone worktree:\n%s", list)
	}
}

// Run from elsewhere, with no other worktree of the repo to find it by,
// remove can't reach the branch, and says so.
func TestRemoveSaysWhyItKeptTheBranchOfAWorktreeDeletedByHand(t *testing.T) {
	s := goneWorktree(t)

	out, err := s.wisp(s.home, "remove", "--delete-branch", "feat")
	if err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, out)
	}
	if !strings.Contains(out, "kept branch") || !strings.Contains(out, "backend") {
		t.Errorf("remove didn't say why it kept the branch:\n%s", out)
	}
}

// The picker removes with --allow-unpushed once you've confirmed the
// unpushed commits, which stay on the branch. remove still checks, at
// that moment, for uncommitted changes (an agent may have written some
// since the picker looked) and for commits on a detached HEAD, which no
// branch keeps.
func TestRemoveAllowingUnpushedCommitsStillRefusesToLoseWork(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	wt := s.path("worktrees/feat/backend")
	s.run(wt, "git", "commit", "-q", "--allow-empty", "-m", "on the branch")

	s.write("worktrees/feat/backend/new.txt", "an agent wrote this")
	if out, err := s.wisp(s.home, "remove", "--allow-unpushed", "feat/backend"); err == nil || !strings.Contains(out, "uncommitted") {
		t.Errorf("uncommitted changes: err %v, output %q; want a refusal", err, out)
	}
	os.Remove(filepath.Join(wt, "new.txt"))

	s.run(wt, "git", "checkout", "-q", "--detach")
	s.run(wt, "git", "commit", "-q", "--allow-empty", "-m", "on no branch")
	if out, err := s.wisp(s.home, "remove", "--allow-unpushed", "feat/backend"); err == nil || !strings.Contains(out, "detached") {
		t.Errorf("commits on a detached HEAD: err %v, output %q; want a refusal", err, out)
	}

	s.run(wt, "git", "checkout", "-q", "feat")
	if out, err := s.wisp(s.home, "remove", "--allow-unpushed", "feat/backend"); err != nil {
		t.Errorf("unpushed commits on the branch: %v\n%s", err, out)
	}
	if s.hasRecord(wt) {
		t.Error("the worktree is still there")
	}
}

// forgottenWorktree is a worktree whose worktree git has lost track of:
// its .git file points at an admin folder that isn't there.
func forgottenWorktree(t *testing.T) (*sandbox, string) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	return s, s.path("worktrees/feat/backend")
}

// git can't say what's unsaved in a worktree it has lost track of, so
// remove refuses it without --force, and with --force removes it.
func TestRemoveForceRemovesAWorktreeGitHasLostTrackOf(t *testing.T) {
	s, wt := forgottenWorktree(t)
	os.RemoveAll(s.path("src/backend/.git/worktrees/backend"))

	if out, err := s.wisp(s.home, "remove", "feat/backend"); err == nil {
		t.Fatalf("removed without --force a worktree git can't check:\n%s", out)
	}
	if !s.hasRecord(wt) {
		t.Fatal("the refused remove dropped the record")
	}
	out, err := s.wisp(s.home, "remove", "--force", "feat/backend")
	if err != nil {
		t.Fatalf("wisp remove --force: %v\n%s", err, out)
	}
	if s.hasRecord(wt) {
		t.Errorf("the worktree is still there\n%s", out)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("%s is still there: %v", wt, err)
	}
	if s.hasSession("feat") {
		t.Error("its session is still running")
	}
}

// When the repo still records the worktree but the worktree's .git file
// points elsewhere (the repo moved, say), remove makes git forget it, so
// its branch is free again.
func TestRemoveForceFreesTheBranchOfAWorktreeThatLostItsRepo(t *testing.T) {
	s, wt := forgottenWorktree(t)
	s.write("worktrees/feat/backend/.git", "gitdir: "+s.path("moved/backend/.git/worktrees/backend")+"\n")
	src := s.path("src/backend")

	if out, err := s.wisp(src, "remove", "--force", "feat"); err != nil {
		t.Fatalf("wisp remove --force: %v\n%s", err, out)
	}
	if list := s.run(src, "git", "worktree", "list"); strings.Contains(list, wt) {
		t.Errorf("git still lists the worktree:\n%s", list)
	}
	s.run(src, "git", "branch", "-D", "feat") // git no longer thinks it's checked out
}

// wisp remove <task> removes the whole task: each worktree, the folder and
// the session. --task, which it once needed, is still taken.
func TestRemoveTaskRemovesEveryWorktreeAndTheFolder(t *testing.T) {
	s := taskSandbox(t, "")
	if out, err := s.wisp(s.path("src/backend"), "add", "ENG-2", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	if out, err := s.wisp(s.home, "remove", "ENG-1"); err != nil {
		t.Fatalf("wisp remove ENG-1: %v\n%s", err, out)
	}
	for _, repo := range []string{"backend", "frontend"} {
		if s.hasRecord(s.path("worktrees/ENG-1/" + repo)) {
			t.Errorf("%s's record is still there", repo)
		}
	}
	if exists(s.path("worktrees/ENG-1")) {
		t.Error("the task's folder is still there")
	}
	if s.hasSession("ENG-1") {
		t.Error("the task's session is still running")
	}

	if out, err := s.wisp(s.home, "remove", "--task", "ENG-2"); err != nil {
		t.Fatalf("wisp remove --task ENG-2: %v\n%s", err, out)
	}
	if s.hasRecord(s.path("worktrees/ENG-2/backend")) || exists(s.path("worktrees/ENG-2")) {
		t.Error("wisp remove --task left the task")
	}
}

// wisp remove <task>/<repo> removes that repo's worktree and windows; the
// task, its folder, its other worktrees and its session stay.
func TestRemoveOneWorktreeKeepsTheTask(t *testing.T) {
	s := taskSandbox(t, "")

	if out, err := s.wisp(s.home, "remove", "ENG-1/frontend"); err != nil {
		t.Fatalf("wisp remove ENG-1/frontend: %v\n%s", err, out)
	}
	if s.hasRecord(s.path("worktrees/ENG-1/frontend")) || exists(s.path("worktrees/ENG-1/frontend")) {
		t.Error("frontend's worktree is still there")
	}
	if !s.hasRecord(s.path("worktrees/ENG-1/backend")) || !exists(s.path("worktrees/ENG-1/backend")) {
		t.Error("backend's worktree went too")
	}
	if !s.hasSession("ENG-1") {
		t.Fatal("the task's session stopped")
	}
	s.pane("ENG-1", "backend:terminal")
	if windows := s.tmux("list-windows", "-t", "=ENG-1:", "-F", "#{window_name}"); strings.Contains(windows, "frontend:") {
		t.Errorf("frontend's windows are still open:\n%s", windows)
	}
}

func TestRemovingTheLastWorktreeRemovesTheTask(t *testing.T) {
	s := taskSandbox(t, "")

	for _, name := range []string{"ENG-1/frontend", "ENG-1/backend"} {
		if out, err := s.wisp(s.home, "remove", name); err != nil {
			t.Fatalf("wisp remove %s: %v\n%s", name, err, out)
		}
	}
	if out, _ := s.wisp(s.home, "list", "--all", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("tasks are left:\n%s", out)
	}
	if exists(s.path("worktrees/ENG-1")) {
		t.Error("the task's folder is still there")
	}
	if s.hasSession("ENG-1") {
		t.Error("the task's session is still running")
	}
}

// snapshotted is the task sandbox with a snapshot taken, and ENG-1's id.
func snapshotted(t *testing.T) (*sandbox, task.ID) {
	s := taskSandbox(t, "")
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	st := s.store()
	defer st.Close()
	tk, err := task.FindTask(st, "ENG-1")
	if err != nil {
		t.Fatal(err)
	}
	if snap, err := snapshot.Get(st, tk.ID.Qid()); err != nil || snap == nil {
		t.Fatalf("no snapshot after wisp snapshot: %v", err)
	}
	return s, tk.ID
}

func TestRemovingTheLastWorktreeDeletesTheSessionAndSnapshot(t *testing.T) {
	s, id := snapshotted(t)

	for _, name := range []string{"ENG-1/frontend", "ENG-1/backend"} {
		if out, err := s.wisp(s.home, "remove", name); err != nil {
			t.Fatalf("wisp remove %s: %v\n%s", name, err, out)
		}
	}
	st := s.store()
	defer st.Close()
	if got, err := session.Get(st, id.Qid()); err != nil || got.ID != "" {
		t.Errorf("the session is still recorded: %+v (%v)", got, err)
	}
	if snap, err := snapshot.Get(st, id.Qid()); err != nil || snap != nil {
		t.Errorf("the snapshot is still recorded: %+v (%v)", snap, err)
	}
}

func TestRemovingOneOfTwoWorktreesKeepsTheSession(t *testing.T) {
	s, id := snapshotted(t)

	if out, err := s.wisp(s.home, "remove", "ENG-1/frontend"); err != nil {
		t.Fatalf("wisp remove ENG-1/frontend: %v\n%s", err, out)
	}
	st := s.store()
	defer st.Close()
	if got, err := session.Get(st, id.Qid()); err != nil || got.ID != id.Qid() || got.Name != "ENG-1" {
		t.Errorf("session = %+v (%v), want ENG-1's kept", got, err)
	}
	if snap, err := snapshot.Get(st, id.Qid()); err != nil || snap == nil {
		t.Errorf("the snapshot went (%v)", err)
	}
}

// oldLayoutSandbox has backend/feat in the old layout: a worktree under
// worktree_dir/<repo>/<name>, adopted by wisp import.
func oldLayoutSandbox(t *testing.T) *sandbox {
	s := newSandbox(t, "")
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\nworktree_dir = %q\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n",
		s.path("worktrees"), s.path("old")))
	s.repo("backend")
	s.run(s.path("src/backend"), "git", "worktree", "add", "-q", "-b", "feat", s.path("old/backend/feat"))
	if out, err := s.wisp(s.home, "import"); err != nil {
		t.Fatalf("wisp import: %v\n%s", err, out)
	}
	if !s.hasRecord(s.path("old/backend/feat")) {
		t.Fatal("wisp import didn't adopt old/backend/feat")
	}
	return s
}

// A record in the old layout still shows, but the commands that change
// things send you to wisp migrate.
func TestCommandsOnAnOldLayoutWorktreeSayMigrate(t *testing.T) {
	s := oldLayoutSandbox(t)
	wt := s.path("old/backend/feat")

	for _, args := range [][]string{
		{"remove", "backend/feat"},
		{"remove", "feat"},
		{"remove", "--force", "--task", "feat"},
		{"archive", "backend/feat"},
		{"resume", "--no-attach", "backend/feat"},
		{"setup", "backend/feat"},
		{"rename", "backend/feat", "other"},
	} {
		out, err := s.wisp(s.home, args...)
		if err == nil || !strings.Contains(out, "backend/feat is in the old layout: run wisp migrate first") {
			t.Errorf("wisp %s: err %v, want it sent to wisp migrate\n%s", strings.Join(args, " "), err, out)
		}
	}
	out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach")
	if err == nil || !strings.Contains(out, "run wisp migrate first") {
		t.Errorf("wisp add feat in backend: err %v, want it sent to wisp migrate\n%s", err, out)
	}

	if !s.hasRecord(wt) || !exists(wt) {
		t.Fatal("the old worktree or its record went")
	}
	if out, _ := s.wisp(s.home, "list", "--all"); !strings.Contains(out, "backend/feat") {
		t.Errorf("wisp list --all doesn't show it:\n%s", out)
	}
	if out, err := s.wisp(s.home, "info", "backend/feat"); err != nil || !strings.Contains(out, wt) {
		t.Errorf("wisp info backend/feat: %v\n%s", err, out)
	}
}

// wisp list loads the config twice on the run that imports old records
// and then adopts worktrees from worktree_dir; the warning still prints
// once.
func TestListWarnsAboutTheConfigOnce(t *testing.T) {
	s := newSandbox(t, fmt.Sprintf("worktree_dir = %q\n[repos.\"github.com/acme/app\".hooks]\nbefore-worktree-remove = [\"true\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n", "~/old-worktrees"))
	s.write(".config/wisp/workspaces/old.json", `{"name":"old","repo":"/nowhere/app","repo_name":"app","worktree_path":"/nowhere/old-worktrees/app/old"}`)

	out, err := s.wisp(s.home, "list")
	if err != nil {
		t.Fatalf("wisp list: %v\n%s", err, out)
	}
	if n := strings.Count(out, "wisp: config: before-worktree-remove is now teardown"); n != 1 {
		t.Errorf("the warning printed %d times, want once:\n%s", n, out)
	}
}
