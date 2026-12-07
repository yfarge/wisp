package command

import (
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
