package command

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

	s.typeIn(s.pane("ENG-1", "backend:terminal"), s.bin+" remove --force backend/ENG-1")

	s.waitFor("backend's record to go", func() bool { return !s.hasRecord(wt) })
	s.waitFor("backend's worktree to go", func() bool { return !exists(wt) })
	if !s.hasRecord(s.path("worktrees/ENG-1/frontend")) {
		t.Error("frontend's record went too")
	}
	s.pane("ENG-1", "frontend:terminal")
}

func TestRemovingOneRepoOfATaskLeavesTheOthersServersRunning(t *testing.T) {
	s := taskSandbox(t, "")
	// Port 64002, well away from the blocks of real workspaces.
	s.sql(`UPDATE sessions SET number = 4400 WHERE tmux_name = 'ENG-1'`)
	server := exec.Command("python3", "-c", `import socket,time
s=socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", 64002)); s.listen(); print("up", flush=True); time.sleep(60)`)
	stdout, _ := server.StdoutPipe()
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Process.Kill(); server.Wait() })
	buf := make([]byte, 3)
	if _, err := stdout.Read(buf); err != nil {
		t.Fatalf("the test server didn't start: %v", err)
	}
	exited := make(chan struct{})
	go func() { server.Wait(); close(exited) }()

	if out, err := s.wisp(s.home, "remove", "--force", "backend/ENG-1"); err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, out)
	}
	select {
	case <-exited:
		t.Error("removing backend stopped a server in the task's port block, which frontend still uses")
	default:
	}
}

func TestAFailedRemoveFromInsideTheSessionIsLoggedAndShown(t *testing.T) {
	s := newSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[hooks]\nbefore-workspace-remove = [\"echo boom-from-the-hook; exit 3\"]\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.attach("backend/feat")

	s.typeIn(s.pane("backend/feat", "terminal"), s.bin+" remove --force feat")

	log := s.path("state/wisp/logs/cleanup.log")
	s.waitFor("the hook's output in cleanup.log", func() bool {
		b, _ := exec.Command("cat", log).Output()
		return strings.Contains(string(b), "boom-from-the-hook")
	})
	s.waitFor("tmux to show the failure", func() bool {
		out, _ := s.try(s.home, "tmux", "-L", s.sock, "show-messages")
		return strings.Contains(out, "couldn't remove backend/feat")
	})
	if !s.hasRecord(s.path("worktrees/backend/feat")) {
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
		t.Error("wisp adopted a main checkout as a workspace")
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
	wt := s.path("worktrees/backend/old")
	s.run(s.path("src/backend"), "git", "worktree", "remove", "--force", wt)
	s.run(s.home, "git", "clone", "-q", s.path("origin/backend.git"), wt)
	s.tmux("kill-session", "-t", "=backend/old")

	out, err := s.wisp(s.home, "remove", "--force", "backend/old")
	if err == nil || !strings.Contains(out, "main checkout") {
		t.Errorf("wisp remove: err = %v, want a refusal naming the main checkout\n%s", err, out)
	}
	if !exists(filepath.Join(wt, ".git", "HEAD")) {
		t.Error("the repository went")
	}
}

// worktree_dir/<repo> holds a repo's lone workspaces: a task of that name
// would share the folder.
func TestATaskCantBeNamedLikeARepo(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	s.repo("frontend")
	out, err := s.wisp(s.path("src/backend"), "add", "frontend", "--repos", "backend,frontend", "--no-attach")
	if err == nil || !strings.Contains(out, "repo") {
		t.Errorf("wisp add frontend --repos …: err = %v, want a refusal\n%s", err, out)
	}
}

// The other way round: a repo named like a task would put its workspaces
// in the task's folder, where one may already be another repo's worktree.
func TestARepoNamedLikeATaskCantAddIntoItsFolder(t *testing.T) {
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

// Removing a task's last workspace deletes its folder, but never a
// worktree in it that wisp didn't put there.
func TestRemovingATaskFolderKeepsWorktreesThatArentItsOwn(t *testing.T) {
	folder := t.TempDir()
	os.MkdirAll(filepath.Join(folder, ".claude"), 0o755)
	os.MkdirAll(filepath.Join(folder, "backend"), 0o755) // emptied by the trash
	stray := filepath.Join(folder, "feat")
	os.MkdirAll(stray, 0o755)
	os.WriteFile(filepath.Join(stray, ".git"), []byte("gitdir: /elsewhere\n"), 0o644)
	os.WriteFile(filepath.Join(stray, "work.txt"), []byte("unsaved"), 0o644)

	removeTaskFolder(folder, nil)
	if !exists(filepath.Join(stray, "work.txt")) {
		t.Fatal("deleted another worktree in the task folder")
	}
	if exists(filepath.Join(folder, ".claude")) || exists(filepath.Join(folder, "backend")) {
		t.Error("left the task's own .claude link or an empty folder")
	}

	plain := t.TempDir()
	os.WriteFile(filepath.Join(plain, "notes.md"), []byte("an agent's notes"), 0o644)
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

// Typed in the workspace's own pane, remove runs in the worktree, which is
// in the trash by the time the after-* hooks run.
func TestAfterRemoveHooksRunInAFolderThatStays(t *testing.T) {
	s := newSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[hooks]\nafter-workspace-remove = [\"pwd -P > $HOME/after-pwd\"]\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	wt := s.path("worktrees/backend/feat")
	if out, err := s.wisp(wt, "remove", "--force", "feat"); err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, out)
	}
	b, err := os.ReadFile(s.path("after-pwd"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(b)); got != s.path("src/backend") {
		t.Errorf("after-workspace-remove ran in %s, want the repo, %s", got, s.path("src/backend"))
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
	s.tmux("kill-session", "-t", "=backend/feat:")
	os.RemoveAll(s.path("worktrees/backend/feat"))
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

// Run from elsewhere, with no other workspace of the repo to find it by,
// remove can't reach the branch, and says so.
func TestRemoveSaysWhyItKeptTheBranchOfAWorktreeDeletedByHand(t *testing.T) {
	s := goneWorktree(t)

	out, err := s.wisp(s.home, "remove", "--delete-branch", "backend/feat")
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
	wt := s.path("worktrees/backend/feat")
	s.run(wt, "git", "commit", "-q", "--allow-empty", "-m", "on the branch")

	s.write("worktrees/backend/feat/new.txt", "an agent wrote this")
	if out, err := s.wisp(s.home, "remove", "--allow-unpushed", "backend/feat"); err == nil || !strings.Contains(out, "uncommitted") {
		t.Errorf("uncommitted changes: err %v, output %q; want a refusal", err, out)
	}
	os.Remove(filepath.Join(wt, "new.txt"))

	s.run(wt, "git", "checkout", "-q", "--detach")
	s.run(wt, "git", "commit", "-q", "--allow-empty", "-m", "on no branch")
	if out, err := s.wisp(s.home, "remove", "--allow-unpushed", "backend/feat"); err == nil || !strings.Contains(out, "detached") {
		t.Errorf("commits on a detached HEAD: err %v, output %q; want a refusal", err, out)
	}

	s.run(wt, "git", "checkout", "-q", "feat")
	if out, err := s.wisp(s.home, "remove", "--allow-unpushed", "backend/feat"); err != nil {
		t.Errorf("unpushed commits on the branch: %v\n%s", err, out)
	}
	if s.hasRecord(wt) {
		t.Error("the workspace is still there")
	}
}

// forgottenWorktree is a workspace whose worktree git has lost track of:
// its .git file points at an admin folder that isn't there.
func forgottenWorktree(t *testing.T) (*sandbox, string) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	return s, s.path("worktrees/backend/feat")
}

// git can't say what's unsaved in a worktree it has lost track of, so
// remove refuses it without --force, and with --force removes it.
func TestRemoveForceRemovesAWorktreeGitHasLostTrackOf(t *testing.T) {
	s, wt := forgottenWorktree(t)
	os.RemoveAll(s.path("src/backend/.git/worktrees/feat"))

	if out, err := s.wisp(s.home, "remove", "backend/feat"); err == nil {
		t.Fatalf("removed without --force a worktree git can't check:\n%s", out)
	}
	if !s.hasRecord(wt) {
		t.Fatal("the refused remove dropped the record")
	}
	out, err := s.wisp(s.home, "remove", "--force", "backend/feat")
	if err != nil {
		t.Fatalf("wisp remove --force: %v\n%s", err, out)
	}
	if s.hasRecord(wt) {
		t.Errorf("the workspace is still there\n%s", out)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("%s is still there: %v", wt, err)
	}
	if s.hasSession("backend/feat") {
		t.Error("its session is still running")
	}
}

// When the repo still records the worktree but the worktree's .git file
// points elsewhere (the repo moved, say), remove makes git forget it, so
// its branch is free again.
func TestRemoveForceFreesTheBranchOfAWorktreeThatLostItsRepo(t *testing.T) {
	s, wt := forgottenWorktree(t)
	s.write("worktrees/backend/feat/.git", "gitdir: "+s.path("moved/backend/.git/worktrees/feat")+"\n")
	src := s.path("src/backend")

	if out, err := s.wisp(src, "remove", "--force", "feat"); err != nil {
		t.Fatalf("wisp remove --force: %v\n%s", err, out)
	}
	if list := s.run(src, "git", "worktree", "list"); strings.Contains(list, wt) {
		t.Errorf("git still lists the worktree:\n%s", list)
	}
	s.run(src, "git", "branch", "-D", "feat") // git no longer thinks it's checked out
}
