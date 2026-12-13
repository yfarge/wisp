package command

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/domain-orchestration/rename"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// renameRecords runs the rename workflow's records step alone, as the
// user, in one transaction, as the engine runs it: taskID's worktrees
// take newName, and the task and its session newTaskName, each path
// moving from oldFolder to newFolder. A failure in any part rolls it all
// back.
func renameRecords(st *sqlite.Store, taskID task.ID, newName, newTaskName, oldFolder, newFolder string) error {
	members, err := task.Members(st, taskID)
	if err != nil {
		return err
	}
	in := rename.Input{TaskID: taskID, OldName: members[0].Name, NewName: newName, NewSession: newTaskName,
		OldFolder: oldFolder, NewFolder: newFolder}
	for _, w := range members {
		in.Moves = append(in.Moves, rename.Move{Worktree: w.ID, Repo: w.RepoName, From: w.Path, To: task.MovePath(w.Path, oldFolder, newFolder)})
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	records := rename.Workflow(rename.Steps{}).Activities["records"]
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ctx := actor.With(context.Background(), actor.Actor{Kind: actor.User})
	if _, err := records.Do(ctx, activity.Call{Input: raw, Tx: tx, Out: io.Discard, Stdout: io.Discard}); err != nil {
		return err
	}
	return tx.Commit()
}

// The rename steps wisp's command fills check task/rename first: with no
// caller they refuse, and do nothing.
func TestRenameStepsRefuseWithoutACaller(t *testing.T) {
	st, id, folder := movingTask(t)
	steps := renameSteps(st, &config.Config{})
	none := context.Background()
	if err := steps.LinkConversations(none, id, folder, folder+"-2"); !errors.Is(err, policycheck.ErrNoCaller) {
		t.Errorf("LinkConversations with no caller = %v, want ErrNoCaller", err)
	}
	if err := steps.RunRenameHooks(none, id, "ENG-1"); !errors.Is(err, policycheck.ErrNoCaller) {
		t.Errorf("RunRenameHooks with no caller = %v, want ErrNoCaller", err)
	}
}
