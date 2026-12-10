package command

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"wisp/lib/gateway/sqlite"
	"wisp/pick"
)

// A worktree deleted by hand after wisp made it shows as gone in wisp
// list, wisp info and the picker, which doesn't offer to start it.
func TestAWorktreeDeletedByHandShowsAsGone(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "gone", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.home, "archive", "gone"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	if err := os.RemoveAll(s.path("worktrees/gone/backend")); err != nil {
		t.Fatal(err)
	}

	if out, _ := s.wisp(s.home, "list", "--all"); !strings.Contains(out, "worktree gone") {
		t.Errorf("wisp list --all doesn't say the worktree is gone:\n%s", out)
	}
	if out, _ := s.wisp(s.home, "info", "gone"); !strings.Contains(out, "worktree missing") {
		t.Errorf("wisp info doesn't say the worktree is missing:\n%s", out)
	}
	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	items, err := pick.Load(st)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || !items[0].Repos[0].Gone {
		t.Errorf("the picker's item doesn't know its worktree is gone: %+v", items[0].Repos)
	}
}

func TestListMarksStateAndHidesArchived(t *testing.T) {
	r := []listRepo{{Repo: "r"}}
	entries := []listTask{
		{Name: "live", Repos: r, Live: true},
		{Name: "quiet", Repos: r},
		{Name: "old", Repos: r, Dormant: true},
		{Name: "away", Repos: r, Archived: true},
	}
	var out bytes.Buffer
	printTable(&out, visible(entries, false))
	got := out.String()
	for _, want := range []string{"live", "active", "quiet", "no session", "old", "☾ dormant"} {
		if !strings.Contains(got, want) {
			t.Errorf("table lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "away") {
		t.Errorf("an archived task shows by default:\n%s", got)
	}
	out.Reset()
	printTable(&out, visible(entries, true))
	if !strings.Contains(out.String(), "archived") {
		t.Errorf("--all hides the archived one:\n%s", out.String())
	}
}

// wisp list has a row per task naming its repos; --json an object per task
// with a repos array.
func TestListShowsOneRowPerTaskWithItsRepos(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	out, err := s.wisp(s.home, "list")
	if err != nil || !strings.Contains(out, "feat  backend, frontend") {
		t.Errorf("wisp list: %v, want a row feat  backend, frontend\n%s", err, out)
	}

	out, err = s.wisp(s.home, "list", "--json")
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
	if tk["name"] != "feat" || tk["folder"] != s.path("worktrees/feat") || tk["live"] != true {
		t.Errorf("task: %v", tk)
	}
	repos, _ := tk["repos"].([]any)
	if len(repos) != 2 {
		t.Fatalf("repos: %v", tk["repos"])
	}
	for i, name := range []string{"backend", "frontend"} {
		r, _ := repos[i].(map[string]any)
		if r["repo"] != name || r["path"] != s.path("worktrees/feat/"+name) || r["branch"] != "feat" || r["missing"] != false {
			t.Errorf("repo %d: %v", i, r)
		}
	}
}

func TestListShowsTheFirstAgentsTitleWhenThereIsNoOutcome(t *testing.T) {
	r := []listRepo{{Repo: "r"}}
	var out bytes.Buffer
	printTable(&out, []listTask{
		{Name: "titled", Repos: r, Title: "Fix the flaky login test"},
		{Name: "outcome", Repos: r, About: "Ship it", Title: "ignored"},
	})
	got := out.String()
	if !strings.Contains(got, "(Fix the flaky login test)") || !strings.Contains(got, "Ship it") || strings.Contains(got, "ignored") {
		t.Errorf("table:\n%s", got)
	}
}

func TestListJSONKeepsOnlyTheStoredOutcome(t *testing.T) {
	b, _ := json.Marshal(listTask{Name: "x", Title: "from an agent"})
	if strings.Contains(string(b), "from an agent") || !strings.Contains(string(b), `"about":""`) {
		t.Errorf("json = %s", b)
	}
}

func TestListFindsTheFirstAgentsTitle(t *testing.T) {
	items := []*pick.Item{
		{Key: "feat", Agents: []*pick.Agent{{Title: "first"}, {Title: "second"}}},
		{Key: "bare"},
	}
	got := titlesByTask(items)
	if got["feat"] != "first" || got["bare"] != "" {
		t.Errorf("titles = %v", got)
	}
}

func TestNoUserFacingTextSaysWorkspace(t *testing.T) {
	var b strings.Builder
	printTable(&b, []listTask{{Name: "ENG-1", Repos: []listRepo{{Repo: "backend"}}}})
	printTable(&b, nil)
	if strings.Contains(strings.ToLower(b.String()), "workspace") {
		t.Errorf("wisp list says workspace:\n%s", b.String())
	}
}
