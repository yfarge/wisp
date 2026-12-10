package task

import (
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
	if err := CreateInTask(st, b, "/tmp/worktrees/ENG-1"); err != nil {
		t.Fatal(err)
	}
	if err := CreateInTask(st, f, "/tmp/worktrees/ENG-1"); err != nil {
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
	if err := CreateInTask(st, taskWorktree("backend", "ENG-1"), "/tmp/worktrees/ENG-1"); err == nil {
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

func TestDeletingATasksLastWorktreeDeletesItsSession(t *testing.T) {
	st := testStore(t)
	b, f := taskWorktree("backend", "ENG-1"), taskWorktree("frontend", "ENG-1")
	if err := CreateInTask(st, b, "/tmp/worktrees/ENG-1"); err != nil {
		t.Fatal(err)
	}
	if err := CreateInTask(st, f, "/tmp/worktrees/ENG-1"); err != nil {
		t.Fatal(err)
	}
	if err := Delete(st, b); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM tasks`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("sessions after removing one = %d, want the task's kept", n)
	}
	if err := Delete(st, f); err != nil {
		t.Fatal(err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM tasks`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("sessions after removing both = %d", n)
	}
}
