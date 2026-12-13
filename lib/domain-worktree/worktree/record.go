package worktree

import (
	"time"

	"wisp/lib/common/qid"
)

// ID is a worktree's id: a qid of entity worktree.
type ID = qid.Of[qid.Worktree]

// NewID makes the id of a worktree created at now.
func NewID(now time.Time) ID { return qid.NewOf[qid.Worktree](now) }

// ParseID accepts a worktree's qid and refuses any other text.
func ParseID(s string) (ID, error) { return qid.ParseOf[qid.Worktree](s) }

// Worktree is one checkout as wisp records it. It knows nothing of tasks.
type Worktree struct {
	ID                         ID
	Repo, RepoName, Name, Path string    // Repo: github.com/acme/backend; RepoName: backend
	CreatedAt, LastActivity    time.Time // LastActivity is zero when none
	Archived, Adopted, Missing bool      // Missing: its folder is gone
	AddedBy                    AddedBy   // zero when not known
}

// AddedBy is who added a worktree, as added_by records it: Kind "user" or
// "agent", and for an agent the task it acted from, its pane and the agent
// itself, each when known. The zero AddedBy is "not known" (NULL): a worktree from before the
// event log, or one imported.
type AddedBy struct {
	Kind    string `json:"kind"`
	TaskID  string `json:"task_id,omitempty"`
	Pane    string `json:"pane,omitempty"`
	AgentID string `json:"agent_id,omitempty"`
}

// Qualified is the name that always works: repo/name, or name when the
// repo's name isn't known.
func (w Worktree) Qualified() string {
	if w.RepoName == "" {
		return w.Name
	}
	return w.RepoName + "/" + w.Name
}
