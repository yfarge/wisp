package members

import (
	"wisp/lib/common/qid"
	"wisp/lib/domain-task/members/internal/db"
	"wisp/lib/domain-worktree/worktree"
)

// fromRow reads a member row: the worktree and the task it is in.
func fromRow(r db.TaskMember) (worktree.ID, qid.Of[qid.Task]) {
	return worktree.ID(r.WorktreeID), qid.Of[qid.Task](r.TaskID)
}

// addParams is the member row that puts a worktree in a task.
func addParams(taskID qid.Of[qid.Task], worktreeID worktree.ID) db.AddMemberParams {
	return db.AddMemberParams{WorktreeID: string(worktreeID), TaskID: string(taskID)}
}
