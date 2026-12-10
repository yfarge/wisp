package task

import (
	"strings"
	"testing"
)

func taskWorktree(repoName, task string) *Worktree {
	w := newWorktree(repoName, task)
	w.Path = "/tmp/worktrees/" + task + "/" + repoName
	return w
}

func TestATasksWorktreesShareOneSession(t *testing.T) {
	st := testStore(t)
	b := taskWorktree("backend", "ENG-1")
	f := taskWorktree("frontend", "ENG-1")
	if _, err := CreateInTask(st.DB, b, "/tmp/worktrees/ENG-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateInTask(st.DB, f, "/tmp/worktrees/ENG-1"); err != nil {
		t.Fatal(err)
	}
	if b.TaskID != f.TaskID || b.SessionName() != "ENG-1" || !b.InTask || b.Folder != "/tmp/worktrees/ENG-1" {
		t.Fatalf("backend %+v\nfrontend %+v", b, f)
	}
	got, _ := Resolve(st, "frontend/ENG-1", "")
	if got.SessionName() != "ENG-1" || !got.InTask || got.Folder != "/tmp/worktrees/ENG-1" {
		t.Errorf("read back: %+v", got)
	}
	members, err := Members(st, b.TaskID)
	if err != nil || len(members) != 2 || members[0].RepoName != "backend" || members[1].RepoName != "frontend" {
		t.Errorf("Members = %v, %v", members, err)
	}
	if _, err := CreateInTask(st.DB, taskWorktree("backend", "ENG-1"), "/tmp/worktrees/ENG-1"); err == nil {
		t.Error("a repo went into a task twice")
	}
}

func TestALoneWorktreeIsItsOwnSession(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorktree("backend", "solo"))
	got, _ := Resolve(st, "backend/solo", "")
	if got.SessionName() != "backend/solo" || got.InTask || got.Folder != w.Path {
		t.Errorf("lone worktree = %+v", got)
	}
}

func TestCreateInTaskSaysWhenItMadeTheTask(t *testing.T) {
	st := testStore(t)
	newTask, err := CreateInTask(st.DB, taskWorktree("backend", "ENG-1"), "/tmp/worktrees/ENG-1")
	if err != nil || !newTask {
		t.Errorf("the first repo: newTask = %v, %v; want true", newTask, err)
	}
	newTask, err = CreateInTask(st.DB, taskWorktree("frontend", "ENG-1"), "/tmp/worktrees/ENG-1")
	if err != nil || newTask {
		t.Errorf("the second repo: newTask = %v, %v; want false", newTask, err)
	}
}

func TestDeleteSaysWhenTheTaskWentWithItsLastWorktree(t *testing.T) {
	st := testStore(t)
	b, f := taskWorktree("backend", "ENG-1"), taskWorktree("frontend", "ENG-1")
	if _, err := CreateInTask(st.DB, b, "/tmp/worktrees/ENG-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateInTask(st.DB, f, "/tmp/worktrees/ENG-1"); err != nil {
		t.Fatal(err)
	}
	taskGone, err := Delete(st.DB, b)
	if err != nil || taskGone {
		t.Fatalf("removing one: taskGone = %v, %v; want false", taskGone, err)
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM task`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("tasks after removing one = %d (%v), want the task kept", n, err)
	}
	taskGone, err = Delete(st.DB, f)
	if err != nil || !taskGone {
		t.Fatalf("removing the last: taskGone = %v, %v; want true", taskGone, err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM task`).Scan(&n); err != nil || n != 0 {
		t.Errorf("tasks after removing both = %d (%v)", n, err)
	}
}

// A worktree is in a task when its task's folder isn't the worktree: an
// old-layout record's folder is its worktree; a task's holds its worktrees.

func TestAWorktreeIsInATaskWhenItsFolderIsntTheTasks(t *testing.T) {
	st := testStore(t)
	w := taskWorktree("backend", "ENG-1")
	if _, err := CreateInTask(st.DB, w, "/tmp/worktrees/ENG-1"); err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(st, "backend/ENG-1", "")
	if err != nil || !got.InTask {
		t.Errorf("InTask = false for %+v, %v", got, err)
	}
}

func TestAnOldLayoutRecordIsNotInATask(t *testing.T) {
	st := testStore(t)
	mustCreate(t, st, newWorktree("backend", "solo"))
	got, err := Resolve(st, "backend/solo", "")
	if err != nil || got.InTask {
		t.Errorf("InTask = true for %+v, %v", got, err)
	}
}

func TestCreateInTaskRefusesASessionThatIsntATask(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorktree("backend", "x"))
	// An old-layout record named like the task: its folder is its worktree.
	if _, err := st.DB.Exec("UPDATE task SET name = 'ENG-1' WHERE id = ?", w.TaskID); err != nil {
		t.Fatal(err)
	}
	_, err := CreateInTask(st.DB, taskWorktree("frontend", "ENG-1"), "/tmp/worktrees/ENG-1")
	if err == nil || !strings.Contains(err.Error(), "isn't a task") {
		t.Errorf("err = %v, want a refusal", err)
	}
}
