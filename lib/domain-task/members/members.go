package members

import (
	"context"
	"database/sql"
	"errors"

	"wisp/lib/common/qid"
	"wisp/lib/domain-task/members/internal/db"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// Add puts a worktree in a task, in the caller's transaction. A worktree
// already in a task can't be added again.
func Add(tx sqlite.Execer, taskID qid.Of[qid.Task], worktreeID worktree.ID) error {
	return db.New(tx).AddMember(background, addParams(taskID, worktreeID))
}

// Remove takes a worktree out of its task. A worktree in no task is fine.
func Remove(tx sqlite.Execer, worktreeID worktree.ID) error {
	return db.New(tx).RemoveMember(background, string(worktreeID))
}

// TaskOf gives the id of the task a worktree is in, "" when none.
func TaskOf(q sqlite.Tx, worktreeID worktree.ID) (qid.Of[qid.Task], error) {
	taskID, err := db.New(q).TaskOfWorktree(background, string(worktreeID))
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return qid.Of[qid.Task](taskID), err
}

// WorktreesOf gives the ids of a task's worktrees, in no order.
func WorktreesOf(q sqlite.Tx, taskID qid.Of[qid.Task]) ([]worktree.ID, error) {
	ids, err := db.New(q).WorktreesOfTask(background, string(taskID))
	if err != nil {
		return nil, err
	}
	return qid.OfAll[qid.Worktree](ids), nil
}

// All maps each worktree in a task to its task's id.
func All(q sqlite.Tx) (map[worktree.ID]qid.Of[qid.Task], error) {
	rows, err := db.New(q).AllMembers(background)
	if err != nil {
		return nil, err
	}
	out := map[worktree.ID]qid.Of[qid.Task]{}
	for _, r := range rows {
		worktreeID, taskID := fromRow(r)
		out[worktreeID] = taskID
	}
	return out, nil
}
