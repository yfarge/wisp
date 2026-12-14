package api_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// GET /v1/prune is wisp prune's plan: the worktrees with no session
// untouched for longer than older-than days, and those whose worktree is
// gone, each with the names wisp archive and wisp remove take and its
// folder, which the client measures. The fixture's folders aren't git
// worktrees, so every one of them is gone.
func TestPrunePlanListsTheWorktreesToPutAway(t *testing.T) {
	d := fixture(t)
	var plan wire.PrunePlan
	if err := d.get(t, d.home, wire.PathPrune+"?older-than=30", &plan); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range plan.Candidates {
		got = append(got, c.Worktree+" "+c.Task+" "+c.State)
	}
	want := []string{"feat-x/backend feat-x worktree gone", "backend/old backend/old worktree gone",
		"other/backend other worktree gone", "feat-x/frontend feat-x worktree gone"}
	if !slices.Equal(got, want) {
		t.Errorf("candidates %q, want %q", got, want)
	}
	if len(plan.Candidates) > 0 {
		if c := plan.Candidates[0]; c.Path != filepath.Join(d.tasksDir, "feat-x", "backend") || c.Archived || !c.Idle.IsZero() {
			t.Errorf("feat-x/backend is %+v, want its folder, not archived, idle since nothing known", c)
		}
	}
}

// An agent may run wisp prune: the plan is the same for it, and each
// answer's archive or remove is checked as the caller.
func TestAnAgentsPrunePlanIsAnswered(t *testing.T) {
	var feat func(daemon) *client.Client
	d := fixture(t, func(st *sqlite.Store) { feat = agentOf(t, st, "feat-x", 7) })
	var plan wire.PrunePlan
	if err := feat(d).Do(context.Background(), 5*time.Second, "GET", wire.PathPrune+"?older-than=30", nil, &plan); err != nil || len(plan.Candidates) != 4 {
		t.Errorf("an agent's plan = %+v, %v; want the four candidates", plan, err)
	}
}

// older-than is a whole number of days, more than none.
func TestAPrunePlanNeedsItsAge(t *testing.T) {
	d := fixture(t)
	for _, q := range []string{"", "?older-than=", "?older-than=x", "?older-than=0", "?older-than=-3"} {
		err := d.get(t, d.home, wire.PathPrune+q, &wire.PrunePlan{})
		if we, ok := errors.AsType[*wire.Error](err); !ok || we.Code != string(errs.Usage) {
			t.Errorf("GET %s = %v, want a usage error", wire.PathPrune+q, err)
		}
	}
}
