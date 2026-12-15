package command

import (
	"encoding/json"
	"strings"
	"testing"
)

// wisp list has a row per task naming its repos; --json an object per task
// with a repos array.
func TestListShowsOneRowPerTaskWithItsRepos(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	out, err := s.Wisp(s.Home, "list")
	if err != nil || !strings.Contains(out, "feat  backend, frontend") {
		t.Errorf("wisp list: %v, want a row feat  backend, frontend\n%s", err, out)
	}

	out, err = s.Wisp(s.Home, "list", "--json")
	if err != nil {
		t.Fatalf("wisp list --json: %v\n%s", err, out)
	}
	var tasks []map[string]any
	if err := json.Unmarshal([]byte(out), &tasks); err != nil {
		t.Fatalf("wisp list --json: %v\n%s", err, out)
	}
	if len(tasks) != 1 {
		t.Fatalf("%d objects, want one, for the task\n%s", len(tasks), out)
	}
	tk := tasks[0]
	for _, k := range []string{"name", "folder", "repos", "archived", "live", "dormant"} {
		if _, ok := tk[k]; !ok {
			t.Errorf("no %q in %v", k, tk)
		}
	}
	if tk["name"] != "feat" || tk["folder"] != s.Path("worktrees/feat") || tk["live"] != true {
		t.Errorf("task: %v", tk)
	}
	repos, _ := tk["repos"].([]any)
	if len(repos) != 2 {
		t.Fatalf("repos: %v", tk["repos"])
	}
	for i, name := range []string{"backend", "frontend"} {
		r, _ := repos[i].(map[string]any)
		if r["repo"] != name || r["path"] != s.Path("worktrees/feat/"+name) || r["branch"] != "feat" || r["missing"] != false {
			t.Errorf("repo %d: %v", i, r)
		}
	}
}
