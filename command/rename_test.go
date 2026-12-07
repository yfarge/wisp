package command

import (
	"testing"

	"wisp/workspace"
)

func TestRenamedFolderKeepsTheParent(t *testing.T) {
	task := &workspace.Workspace{Name: "ENG-1", RepoName: "backend", WorktreePath: "/wt/ENG-1/backend", Folder: "/wt/ENG-1", InTask: true}
	if old, nw := renamedFolder(task, "ENG-2"); old != "/wt/ENG-1" || nw != "/wt/ENG-2" {
		t.Errorf("task: %q → %q", old, nw)
	}
	lone := &workspace.Workspace{Name: "a", RepoName: "backend", WorktreePath: "/wt/backend/a", Folder: "/wt/backend/a"}
	if old, nw := renamedFolder(lone, "b"); old != "/wt/backend/a" || nw != "/wt/backend/b" {
		t.Errorf("lone: %q → %q", old, nw)
	}
	// Records from before sessions had a folder use the worktree.
	bare := &workspace.Workspace{Name: "a", RepoName: "backend", WorktreePath: "/wt/backend/a"}
	if old, nw := renamedFolder(bare, "b"); old != "/wt/backend/a" || nw != "/wt/backend/b" {
		t.Errorf("no folder: %q → %q", old, nw)
	}
}

func TestClaudeProjectLinkFollowsClaudesFolderNames(t *testing.T) {
	tr := "/h/.claude/projects/-wt-ENG-1-backend/abc.jsonl"
	link, target, ok := claudeProjectLink(tr, "/wt/ENG-1", "/wt/ENG-2")
	if !ok || target != "/h/.claude/projects/-wt-ENG-1-backend" || link != "/h/.claude/projects/-wt-ENG-2-backend" {
		t.Errorf("link %q → %q, %v", link, target, ok)
	}
	// The folder itself, and one whose name has . and _, which become dashes too.
	if link, _, ok := claudeProjectLink("/h/p/-wt-ENG-1/i.jsonl", "/wt/ENG-1", "/wt/ENG-2"); !ok || link != "/h/p/-wt-ENG-2" {
		t.Errorf("the folder itself: %q, %v", link, ok)
	}
	if link, _, ok := claudeProjectLink("/h/p/-wt-a-b--claude/i.jsonl", "/wt/a_b", "/wt/c.d"); !ok || link != "/h/p/-wt-c-d--claude" {
		t.Errorf("with . and _: %q, %v", link, ok)
	}
	// A conversation started outside the folder isn't touched, nor a sibling sharing the prefix.
	for _, tr := range []string{"/h/p/-somewhere-else/i.jsonl", "/h/p/-wt-ENG-10/i.jsonl"} {
		if _, _, ok := claudeProjectLink(tr, "/wt/ENG-1", "/wt/ENG-2"); ok {
			t.Errorf("linked %s", tr)
		}
	}
}
