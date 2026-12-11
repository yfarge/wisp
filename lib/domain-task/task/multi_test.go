package task_test

import (
	"testing"
	"time"

	"wisp/lib/common/qid"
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
	b := mustAdd(t, st, taskWorktree("backend", "ENG-1"), "/tmp/worktrees/ENG-1")
	f := mustAdd(t, st, taskWorktree("frontend", "ENG-1"), "/tmp/worktrees/ENG-1")
	if b.TaskID != f.TaskID || b.SessionName() != "ENG-1" || !b.InTask || b.Folder != "/tmp/worktrees/ENG-1" {
		t.Fatalf("backend %+v\nfrontend %+v", b, f)
	}
	got, _ := task.Resolve(st, "frontend/ENG-1", "")
	if got.SessionName() != "ENG-1" || !got.InTask || got.Folder != "/tmp/worktrees/ENG-1" {
		t.Errorf("read back: %+v", got)
	}
	members, err := task.Members(st, b.TaskID)
	if err != nil || len(members) != 2 || members[0].RepoName != "backend" || members[1].RepoName != "frontend" {
		t.Errorf("Members = %v, %v", members, err)
	}
	if err := tasktest.Add(st, taskWorktree("backend", "ENG-1"), "/tmp/worktrees/ENG-1"); err == nil {
		t.Error("a repo went into a task twice")
	}
}

func TestALoneWorktreeIsItsOwnSession(t *testing.T) {
	st := testStore(t)
	w := mustAddOldLayout(t, st, newWorktree("backend", "solo"))
	got, _ := task.Resolve(st, "backend/solo", "")
	if got.SessionName() != "backend/solo" || got.InTask || got.Folder != w.Path {
		t.Errorf("lone worktree = %+v", got)
	}
}

func TestCreateInTaskSaysWhenItMadeTheTask(t *testing.T) {
	st := testStore(t)
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	taskID, newTask, err := task.CreateInTask(tx, "ENG-1", "/tmp/worktrees/ENG-1", time.Now(), "")
	if _, perr := qid.ParseOf[qid.Task](string(taskID)); err != nil || !newTask || perr != nil {
		t.Errorf("the first repo: %q, newTask = %v, %v; want a new task", taskID, newTask, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	b := mustAdd(t, st, taskWorktree("backend", "ENG-1"), "/tmp/worktrees/ENG-1")
	taskID, newTask, err = task.CreateInTask(st.DB, "ENG-1", "/tmp/worktrees/ENG-1", time.Now(), "")
	if err != nil || newTask || taskID != b.TaskID {
		t.Errorf("the second repo: %q, newTask = %v, %v; want %q, false", taskID, newTask, err, b.TaskID)
	}
}

// A worktree is in a task when its task's folder isn't the worktree: an
// old-layout record's folder is its worktree; a task's holds its worktrees.

func TestAWorktreeIsInATaskWhenItsFolderIsntTheTasks(t *testing.T) {
	st := testStore(t)
	mustAdd(t, st, taskWorktree("backend", "ENG-1"), "/tmp/worktrees/ENG-1")
	got, err := task.Resolve(st, "backend/ENG-1", "")
	if err != nil || !got.InTask {
		t.Errorf("InTask = false for %+v, %v", got, err)
	}
}

func TestAnOldLayoutRecordIsNotInATask(t *testing.T) {
	st := testStore(t)
	mustAddOldLayout(t, st, newWorktree("backend", "solo"))
	got, err := task.Resolve(st, "backend/solo", "")
	if err != nil || got.InTask {
		t.Errorf("InTask = true for %+v, %v", got, err)
	}
}

func TestCreateInTaskRefusesASessionThatIsntATask(t *testing.T) {
	st := testStore(t)
	w := mustAddOldLayout(t, st, newWorktree("backend", "x"))
	// An old-layout record named like the task: its folder is its worktree.
	if _, err := st.DB.Exec("UPDATE task SET name = 'ENG-1' WHERE id = ?", w.TaskID); err != nil {
		t.Fatal(err)
	}
	_, _, err := task.CreateInTask(st.DB, "ENG-1", "/tmp/worktrees/ENG-1", w.CreatedAt, "")
	if err == nil || err.Error() != "a session called 'ENG-1' exists and isn't a task" {
		t.Errorf("err = %v, want a refusal", err)
	}
}
