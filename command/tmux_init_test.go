package command

import (
	"testing"
	"time"
)

// wisp tmux-init starts no purge, and reads no config, nor the store
// (WISP_FORBID_STORE=1, forbidStoreFor): wispd's purge
// chore runs at its start and hourly (7b-5 F10), so the trash a remove
// left is emptied without it.
func TestTmuxInitStartsNoPurge(t *testing.T) {
	s := newSandbox(t, "")
	s.write("worktrees/.trash/backend-old-20260101-000000/left.txt", "x")
	if out, err := s.wisp(s.home, "tmux-init"); err != nil {
		t.Fatalf("wisp tmux-init: %v\n%s", err, out)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if exists(s.path("state/wisp/logs/purge.log")) || !exists(s.path("worktrees/.trash/backend-old-20260101-000000")) {
			t.Fatal("wisp tmux-init started a purge")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// wisp snapshot, which tmux's hooks run, asks wispd for the snapshots
// (POST /v1/snapshot) and opens no store (WISP_FORBID_STORE=1,
// forbidStoreFor): wispd captures the sessions a
// moment later.
func TestSnapshotAsksWispd(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.sql(`DELETE FROM snapshot`)
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	s.waitFor("wispd to capture feat's session", func() bool {
		return s.query(`SELECT COUNT(*) FROM snapshot`) != "0"
	})
}
