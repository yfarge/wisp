package prune

import (
	"strings"
	"testing"
	"time"

	"wisp/lib/domain-task/task"
)

// The candidates are the worktrees with no session untouched for longer
// than the age, archived or not, and those whose worktree is gone: a
// running session, recent activity or a recent commit keeps one out.
func TestCandidates(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	old, recent := now.AddDate(0, 0, -45), now.AddDate(0, 0, -5)
	ws := func(name string, archived, missing bool, activity time.Time) *task.Worktree {
		return &task.Worktree{Name: name, RepoName: "backend", TaskName: name, Path: "/wt/" + name, Archived: archived, Missing: missing, LastActivity: activity}
	}
	all := []*task.Worktree{
		ws("dormant", false, false, old),
		ws("busy", false, false, recent),
		ws("running", false, false, old),
		ws("adopted", true, false, time.Time{}),
		ws("gone", false, true, time.Time{}),
	}
	live := map[string]bool{"running": true}
	commits := map[string]time.Time{"/wt/adopted": old, "/wt/busy": old, "/wt/dormant": old}
	isWorktree := func(p string) bool { return p != "/wt/gone" }
	got := Candidates(all, live, func(p string) time.Time { return commits[p] }, isWorktree, now, 30*24*time.Hour)
	var names []string
	for _, c := range got {
		names = append(names, c.Worktree.Name+":"+c.State)
	}
	if strings.Join(names, " ") != "dormant:dormant adopted:archived gone:worktree gone" {
		t.Errorf("candidates = %q", names)
	}
	if !got[0].Idle.Equal(old) || !got[2].Idle.IsZero() {
		t.Errorf("idle since %v and %v, want %v and none", got[0].Idle, got[2].Idle, old)
	}
}
