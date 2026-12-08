package task

import (
	"testing"
)

func taskWorkspace(repoName, task string) *Worktree {
	w := newWorkspace(repoName, task)
	w.Path = "/tmp/worktrees/" + task + "/" + repoName
	return w
}

func TestATasksWorkspacesShareOneSession(t *testing.T) {
	st := testStore(t)
	b := taskWorkspace("backend", "ENG-1")
	f := taskWorkspace("frontend", "ENG-1")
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
	if err := CreateInTask(st, taskWorkspace("backend", "ENG-1"), "/tmp/worktrees/ENG-1"); err == nil {
		t.Error("a repo went into a task twice")
	}
}

func TestALoneWorkspaceIsItsOwnSession(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorkspace("backend", "solo"))
	got, _ := Resolve(st, "backend/solo", "")
	if got.SessionName() != "backend/solo" || got.InTask || got.Folder != w.Path {
		t.Errorf("lone workspace = %+v", got)
	}
}

func TestDeletingATasksLastWorkspaceDeletesItsSession(t *testing.T) {
	st := testStore(t)
	b, f := taskWorkspace("backend", "ENG-1"), taskWorkspace("frontend", "ENG-1")
	CreateInTask(st, b, "/tmp/worktrees/ENG-1")
	CreateInTask(st, f, "/tmp/worktrees/ENG-1")
	Delete(st, b)
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM tasks`).Scan(&n)
	if n != 1 {
		t.Fatalf("sessions after removing one = %d, want the task's kept", n)
	}
	Delete(st, f)
	st.DB.QueryRow(`SELECT COUNT(*) FROM tasks`).Scan(&n)
	if n != 0 {
		t.Errorf("sessions after removing both = %d", n)
	}
}
