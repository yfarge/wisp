package command

import (
	"testing"
	"time"

	"wisp/lib/testkit"
)

// wisp tmux-init starts no purge, and reads no config, nor the store
// (WISP_FORBID_STORE=1, testkit.ForbidStoreFor): wispd's purge
// chore runs at its start and hourly (7b-5 F10), so the trash a remove
// left is emptied without it.
func TestTmuxInitStartsNoPurge(t *testing.T) {
	s := newSandbox(t, "")
	s.Write("worktrees/.trash/backend-old-20260101-000000/left.txt", "x")
	if out, err := s.Wisp(s.Home, "tmux-init"); err != nil {
		t.Fatalf("wisp tmux-init: %v\n%s", err, out)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if testkit.Exists(s.Path("state/wisp/logs/purge.log")) || !testkit.Exists(s.Path("worktrees/.trash/backend-old-20260101-000000")) {
			t.Fatal("wisp tmux-init started a purge")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// wisp snapshot, which tmux's hooks run, asks wispd for the snapshots
// (POST /v1/snapshot) and opens no store (WISP_FORBID_STORE=1,
// testkit.ForbidStoreFor): wispd captures the sessions a
// moment later.
func TestSnapshotAsksWispd(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.SQL(`DELETE FROM snapshot`)
	if out, err := s.Wisp(s.Home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	s.WaitFor("wispd to capture feat's session", func() bool {
		return s.query(`SELECT COUNT(*) FROM snapshot`) != "0"
	})
}
