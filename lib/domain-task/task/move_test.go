package task_test

import (
	"testing"

	"wisp/lib/domain-task/task"
)

func TestAMovePutsAgentsAtTheTaskFolderAndNamesWindowsByRepo(t *testing.T) {
	m := task.Move{Name: "feat", From: "/old/backend/feat", To: "/t/feat/backend", Folder: "/t/feat", Repo: "backend",
		AgentWindow: func(name string) bool { return name == "claude" }}
	for _, c := range []struct {
		path  string
		agent bool
		want  string
	}{
		{"/old/backend/feat", true, "/t/feat"},
		{"/old/backend/feat", false, "/t/feat/backend"},
		{"/old/backend/feat/lib", true, "/t/feat/backend/lib"},
		{"/elsewhere", true, "/elsewhere"},
	} {
		if got := m.Path(c.path, c.agent); got != c.want {
			t.Errorf("Path(%s, agent %v) = %s, want %s", c.path, c.agent, got, c.want)
		}
	}
	for name, want := range map[string]string{"claude": "claude", "terminal": "backend:terminal", "backend:server": "backend:server"} {
		if got := m.Window(name); got != want {
			t.Errorf("Window(%s) = %s, want %s", name, got, want)
		}
	}
	task := task.Move{Name: "T", From: "/old/T", To: "/t/T", Folder: "/t/T"}
	if got := task.Window("backend:terminal"); got != "backend:terminal" {
		t.Errorf("a task's window %s is renamed %s", "backend:terminal", got)
	}
	if got := task.Path("/old/T", true); got != "/t/T" {
		t.Errorf("a task's agent at its folder goes to %s, want /t/T", got)
	}
}
