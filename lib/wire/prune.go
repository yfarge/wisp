package wire

import "time"

// PathPrune is wisp prune's plan: GET PathPrune?older-than=<days>,
// answered with PrunePlan. Agents may read it: each answer is an archive
// or a remove (PathArchiveTask, PathRemoveTask), which wispd checks as the
// caller.
const PathPrune = "/v1/prune"

// PrunePlan is what wisp prune offers to put away, in worktree order.
type PrunePlan struct {
	Candidates []PruneCandidate `json:"candidates"`
}

// PruneCandidate is a worktree wisp prune offers to put away: its address
// (task/repo), which wisp remove takes; its task's session name, which
// wisp archive takes; its folder, which the client measures; whether it
// is archived; its state (dormant, archived or worktree gone); and its
// last activity or commit, whichever is later (zero when none is known).
type PruneCandidate struct {
	Worktree string    `json:"worktree"`
	Task     string    `json:"task"`
	Path     string    `json:"path"`
	State    string    `json:"state"`
	Archived bool      `json:"archived,omitempty"`
	Idle     time.Time `json:"idle,omitzero"`
}
