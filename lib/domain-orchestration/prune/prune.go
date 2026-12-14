package prune

import (
	"context"
	"strings"
	"time"

	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// A candidate's states.
const (
	Dormant  = "dormant"
	Archived = "archived"
	Gone     = "worktree gone"
)

// Candidate is a worktree wisp prune offers to put away: its state, and
// its last activity or commit, whichever is later (zero when none is
// known).
type Candidate struct {
	Worktree *task.Worktree
	State    string
	Idle     time.Time
}

// Plan is wisp prune's candidates at now (Candidates): every worktree,
// against the sessions tmux runs and each worktree's last commit, which
// it reads with git. It checks no caller: anyone may list them.
func Plan(ctx context.Context, st *sqlite.Store, now time.Time, age time.Duration) ([]Candidate, error) {
	all, err := task.List(st)
	if err != nil {
		return nil, err
	}
	live := map[string]bool{}
	if out, err := tmux.ListSessions("#{session_name}"); err == nil {
		for _, s := range strings.Split(out, "\n") {
			live[s] = true
		}
	}
	lastCommit := func(p string) time.Time { return worktree.LastCommit(ctx, p) }
	return Candidates(all, live, lastCommit, worktree.IsWorktree, now, age), nil
}

// Candidates picks the worktrees with no session whose last activity or
// commit is older than age, and those whose worktree is gone.
func Candidates(all []*task.Worktree, live map[string]bool, lastCommit func(string) time.Time, isWorktree func(string) bool, now time.Time, age time.Duration) []Candidate {
	var out []Candidate
	for _, w := range all {
		if live[w.SessionName()] {
			continue
		}
		if !isWorktree(w.Path) {
			out = append(out, Candidate{Worktree: w, State: Gone, Idle: w.LastActivity})
			continue
		}
		commit := lastCommit(w.Path)
		if !task.Dormant(now, age, false, w.LastActivity, commit) {
			continue
		}
		idle := w.LastActivity
		if commit.After(idle) {
			idle = commit
		}
		state := Dormant
		if w.Archived {
			state = Archived
		}
		out = append(out, Candidate{Worktree: w, State: state, Idle: idle})
	}
	return out
}
