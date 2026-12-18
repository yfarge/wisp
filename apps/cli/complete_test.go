package cli

import (
	"reflect"
	"testing"

	"wisp/lib/wire"
)

func TestCompleteOffersCommandsThenNames(t *testing.T) {
	names := []string{"cache-tab", "cache-tab/backend", "backend/bench", "bench"}
	cases := []struct {
		line string
		want []string
	}{
		{"wisp ", completeCommands},
		{"ws re", []string{"remove", "rename", "resume"}},
		{"wisp resume ", names},
		{"wisp resume b", []string{"backend/bench", "bench"}},
		{"ws -v archive ca", []string{"cache-tab", "cache-tab/backend"}},
		{"wisp rename cache-tab ", nil}, // the new name is yours to type
		{"wisp add ", nil},              // a new name
		{"wisp remove bench --f", []string{"--force"}},
		{"wisp list ", nil},
		{"wisp import --", []string{"--dry-run"}},
		{"wisp install-hooks --", []string{"--remove"}},
		{"wisp db ", []string{"restore"}},
		{"wisp db restore ", nil}, // a backup's file name
		{"wisp completion ", []string{"bash", "zsh"}},
		{"wisp pane s", []string{"set-resume", "status"}},
		{"wisp da", []string{"daemon"}},
		{"wisp ag", []string{"agent"}},
		{"wisp agent ", []string{"claude"}},
		{"wisp do", []string{"doctor", "done"}},
		{"wisp doctor ", nil},
		{"wisp daemon ", []string{"install", "logs", "status", "uninstall"}},
		{"wisp daemon install --", []string{"--dry-run"}},
		{"wisp daemon logs -", []string{"--dry-run", "-f", "-n"}},
		{"wisp workflow ", []string{"cancel", "list", "resume", "show"}},
		{"wisp workflow cancel x --", []string{"--abandon", "--all"}},
	}
	for _, c := range cases {
		if got := complete(c.line, names); !reflect.DeepEqual(got, c.want) {
			t.Errorf("complete(%q) = %q, want %q", c.line, got, c.want)
		}
	}
}

// Tab offers each task with a worktree, each of its worktrees as
// <task>/<repo>, and a record from the old layout by its old name.
func TestCompletionNamesAreTasksAndTheirWorktrees(t *testing.T) {
	items := []wire.Task{
		{Name: "feat-x", Session: "feat-x", Repos: []wire.TaskRepo{
			{Repo: "backend", Address: "feat-x/backend", Path: "/wt/feat-x/backend"},
			{Repo: "frontend", Address: "feat-x/frontend", Path: "/wt/feat-x/frontend"},
		}},
		{Name: "backend/bench", Repos: []wire.TaskRepo{{Repo: "backend", Address: "backend/bench", OldLayout: true}}},
		{Name: "empty"}, // no worktree: no row in list or the picker either
	}
	got := namesOf(items)
	want := []string{"backend/bench", "feat-x", "feat-x/backend", "feat-x/frontend"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("names %q, want %q", got, want)
	}
}

func TestCompletionScriptCompletesBothNames(t *testing.T) {
	got := completionScript("zsh", "/u/bin/wisp")
	want := "autoload -U +X bashcompinit && bashcompinit && complete -C '/u/bin/wisp' wisp ws\n"
	if got != want {
		t.Errorf("script = %q, want %q", got, want)
	}
}

// wisp _daemon is what launchd runs: Tab never offers it.
func TestCompletionHidesTheDaemon(t *testing.T) {
	for _, line := range []string{"wisp ", "wisp _", "wisp _d"} {
		for _, s := range complete(line, nil) {
			if s == "_daemon" {
				t.Errorf("complete(%q) offers _daemon", line)
			}
		}
	}
}
