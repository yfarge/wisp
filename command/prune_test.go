package command

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"wisp/lib/domain-task/task"
)

func TestPruneCandidates(t *testing.T) {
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
	got := pruneCandidates(all, live, func(p string) time.Time { return commits[p] }, isWorktree, now, 30*24*time.Hour)
	var names []string
	for _, c := range got {
		names = append(names, c.w.Name+":"+c.state)
	}
	if strings.Join(names, " ") != "dormant:dormant adopted:archived gone:worktree gone" {
		t.Errorf("candidates = %q", names)
	}
}

func TestOlderThanTakesDaysOrWeeks(t *testing.T) {
	for in, want := range map[string]time.Duration{"45": 45 * 24 * time.Hour, "45d": 45 * 24 * time.Hour, "8w": 56 * 24 * time.Hour} {
		if got, err := parseAge(in); err != nil || got != want {
			t.Errorf("parseAge(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "x", "-3", "3h"} {
		if _, err := parseAge(bad); err == nil {
			t.Errorf("parseAge(%q) accepted", bad)
		}
	}
}

func TestAboutSize(t *testing.T) {
	for kb, want := range map[int64]string{0: "-", 512: "about 512 KB", 2048: "about 2 MB", 3 * 1024 * 1024: "about 3.0 GB"} {
		if got := aboutSize(kb); got != want {
			t.Errorf("aboutSize(%d) = %q, want %q", kb, got, want)
		}
	}
}

func TestPruneAsksAboutEachAndNeverForces(t *testing.T) {
	cands := []pruneCandidate{
		{w: &task.Worktree{Name: "a", RepoName: "backend"}, state: "dormant"},
		{w: &task.Worktree{Name: "b", RepoName: "backend"}, state: "dormant", dirty: 2},
		{w: &task.Worktree{Name: "c", RepoName: "backend", Archived: true}, state: "archived"},
	}
	var did []string
	act := func(verb string, c pruneCandidate) error { did = append(did, verb+" "+c.w.Name); return nil }
	var out bytes.Buffer
	askEach(strings.NewReader("r\nr\na\ns\n"), &out, cands, act)
	// b has uncommitted changes: r is refused and asked again, then archived.
	if strings.Join(did, ", ") != "remove a, archive b" {
		t.Errorf("did %q\n%s", did, out.String())
	}
	if !strings.Contains(out.String(), "won't remove backend/b") {
		t.Errorf("no refusal shown:\n%s", out.String())
	}
}

func TestPruneWontRemoveWhatGitCouldntCheck(t *testing.T) {
	cands := []pruneCandidate{
		{w: &task.Worktree{Name: "a", RepoName: "backend"}, state: "dormant", checkErr: errors.New("index file corrupt")},
	}
	var did []string
	act := func(verb string, c pruneCandidate) error { did = append(did, verb+" "+c.w.Name); return nil }
	var out bytes.Buffer
	askEach(strings.NewReader("r\ns\n"), &out, cands, act)
	if len(did) != 0 {
		t.Errorf("did %q\n%s", did, out.String())
	}
	if !strings.Contains(out.String(), "couldn't check") {
		t.Errorf("no reason shown:\n%s", out.String())
	}
}
