package task_test

import (
	"testing"

	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
)

func taskWorktree(repoName, name string) *task.Worktree {
	w := newWorktree(repoName, name)
	w.Path = "/tmp/worktrees/" + name + "/" + repoName
	return w
}

func TestATasksWorktreesShareOneSession(t *testing.T) {
	st := testStore(t)
	b := mustAdd(t, st, taskWorktree("backend", "cache-tab"), "/tmp/worktrees/cache-tab")
	f := mustAdd(t, st, taskWorktree("frontend", "cache-tab"), "/tmp/worktrees/cache-tab")
	if b.TaskID != f.TaskID || b.SessionName() != "cache-tab" || !b.InTask || b.Folder != "/tmp/worktrees/cache-tab" {
		t.Fatalf("backend %+v\nfrontend %+v", b, f)
	}
	got, _ := task.ResolveWorktree(st, "frontend/cache-tab", "")
	if got.SessionName() != "cache-tab" || !got.InTask || got.Folder != "/tmp/worktrees/cache-tab" {
		t.Errorf("read back: %+v", got)
	}
	members, err := task.Members(st, b.TaskID)
	if err != nil || len(members) != 2 || members[0].RepoName != "backend" || members[1].RepoName != "frontend" {
		t.Errorf("Members = %v, %v", members, err)
	}
	if err := tasktest.Add(st, taskWorktree("backend", "cache-tab"), "/tmp/worktrees/cache-tab"); err == nil {
		t.Error("a repo went into a task twice")
	}
}

func TestALoneWorktreeIsItsOwnSession(t *testing.T) {
	st := testStore(t)
	w := mustAddOldLayout(t, st, newWorktree("backend", "solo"))
	got, _ := task.ResolveWorktree(st, "backend/solo", "")
	if got.SessionName() != "backend/solo" || got.InTask || got.Folder != w.Path {
		t.Errorf("lone worktree = %+v", got)
	}
}

// A worktree is in a task when its task's folder isn't the worktree: an
// old-layout record's folder is its worktree; a task's holds its worktrees.

func TestAWorktreeIsInATaskWhenItsFolderIsntTheTasks(t *testing.T) {
	st := testStore(t)
	mustAdd(t, st, taskWorktree("backend", "cache-tab"), "/tmp/worktrees/cache-tab")
	got, err := task.ResolveWorktree(st, "backend/cache-tab", "")
	if err != nil || !got.InTask {
		t.Errorf("InTask = false for %+v, %v", got, err)
	}
}

func TestAnOldLayoutRecordIsNotInATask(t *testing.T) {
	st := testStore(t)
	mustAddOldLayout(t, st, newWorktree("backend", "solo"))
	got, err := task.ResolveWorktree(st, "backend/solo", "")
	if err != nil || got.InTask {
		t.Errorf("InTask = true for %+v, %v", got, err)
	}
}

func TestCreateRecordsRefusesASessionThatIsntATask(t *testing.T) {
	st := testStore(t)
	w := mustAddOldLayout(t, st, newWorktree("backend", "x"))
	// An old-layout record named like the task: its folder is its worktree.
	if _, err := st.DB.Exec("UPDATE task SET name = 'cache-tab' WHERE id = ?", w.TaskID); err != nil {
		t.Fatal(err)
	}
	_, err := createRecords(st, asUser, task.NewRecords{TaskID: newTaskID(), Name: "cache-tab", Folder: "/tmp/worktrees/cache-tab",
		CreatedAt: w.CreatedAt, Checked: w.TaskID})
	if err == nil || err.Error() != "a session called 'cache-tab' exists and isn't a task" {
		t.Errorf("err = %v, want a refusal", err)
	}
}
