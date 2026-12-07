package command

import (
	"fmt"
	"testing"

	"wisp/config"
	"wisp/workspace"
)

func taskMembers() []*workspace.Workspace {
	b := &workspace.Workspace{Name: "ENG-1", RepoName: "backend", Repo: "github.com/acme/backend", WorktreePath: "/wt/ENG-1/backend", Folder: "/wt/ENG-1", Session: "ENG-1", InTask: true}
	f := &workspace.Workspace{Name: "ENG-1", RepoName: "frontend", Repo: "github.com/acme/frontend", WorktreePath: "/wt/ENG-1/frontend", Folder: "/wt/ENG-1", Session: "ENG-1", InTask: true}
	return []*workspace.Workspace{b, f}
}

func TestATaskHasOneAgentWindowAndEachRepos(t *testing.T) {
	cfg := &config.Config{
		Windows: []config.Window{
			{Name: "editor", Command: "nvim ."},
			{Name: "claude", Command: "claude --permission-mode=auto"},
			{Name: "server", Command: "pnpm dev", WaitForSetup: true},
		},
		Restore: config.Restore{Allow: []string{"claude", "omp"}},
	}
	hasSetup := func(w *workspace.Workspace) bool { return w.RepoName == "backend" }
	got := taskWindows(cfg, taskMembers(), "/bin/ws", hasSetup)
	want := []winSpec{
		{"claude", "/wt/ENG-1", "claude --permission-mode=auto"},
		{"backend:editor", "/wt/ENG-1/backend", "nvim ."},
		{"backend:server", "/wt/ENG-1/backend", "'/bin/ws' setup --wait 'backend/ENG-1' && pnpm dev"},
		{"frontend:editor", "/wt/ENG-1/frontend", "nvim ."},
		{"frontend:server", "/wt/ENG-1/frontend", "pnpm dev"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestSetupWindowNames(t *testing.T) {
	m := taskMembers()
	lone := &workspace.Workspace{Name: "x", RepoName: "backend"}
	if setupWindowName(lone) != "setup" || setupWindowName(m[0]) != "backend:setup" {
		t.Errorf("names: %q %q", setupWindowName(lone), setupWindowName(m[0]))
	}
	for name, want := range map[string]bool{"setup": true, "backend:setup": true, "server": false, "backend:server": false} {
		if isSetupWindow(name) != want {
			t.Errorf("isSetupWindow(%q) = %v", name, !want)
		}
	}
}

func TestWindowsOfARepoInATask(t *testing.T) {
	m := taskMembers()
	member, base := windowOwner("frontend:server", m)
	if member != m[1] || base != "server" {
		t.Errorf("frontend:server → %v, %q", member, base)
	}
	member, base = windowOwner("claude", m)
	if member != nil || base != "claude" {
		t.Errorf("claude → %v, %q", member, base)
	}
}

func TestFindRepoTriesHereThenBesideItThenRecords(t *testing.T) {
	isRepo := func(p string) bool { return p == "/code/backend" || p == "/code/frontend" || p == "/other/tools" }
	known := map[string]string{"tools": "/other/tools"}
	cases := map[string]string{"backend": "/code/backend", "frontend": "/code/frontend", "tools": "/other/tools"}
	for name, want := range cases {
		if got, err := findRepo(name, "/code/backend", known, isRepo); err != nil || got != want {
			t.Errorf("findRepo(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := findRepo("cdk", "/code/backend", known, isRepo); err == nil {
		t.Error("found a repo that isn't anywhere")
	}
	if got, _ := findRepo("tools", "", known, isRepo); got != "/other/tools" {
		t.Errorf("outside a repo: %q", got)
	}
}
