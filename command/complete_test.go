package command

import (
	"reflect"
	"testing"

	"wisp/lib/domain-task/task"
)

func TestCompleteOffersCommandsThenNames(t *testing.T) {
	names := []string{"ENG-1", "ENG-1/backend", "backend/bench", "bench"}
	cases := []struct {
		line string
		want []string
	}{
		{"wisp ", completeCommands},
		{"ws re", []string{"remove", "rename", "resume"}},
		{"wisp resume ", names},
		{"wisp resume b", []string{"backend/bench", "bench"}},
		{"ws -v archive CO", []string{"ENG-1", "ENG-1/backend"}},
		{"wisp rename ENG-1 ", nil}, // the new name is yours to type
		{"wisp add ", nil},             // a new name
		{"wisp remove bench --f", []string{"--force"}},
		{"wisp list ", nil},
		{"wisp import --", []string{"--dry-run"}},
		{"wisp install-hooks --", []string{"--remove"}},
		{"wisp db ", []string{"restore"}},
		{"wisp db restore ", nil}, // a backup's file name
		{"wisp completion ", []string{"bash", "zsh"}},
		{"wisp pane s", []string{"set-resume", "status"}},
		{"wisp da", []string{"daemon"}},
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

// Tab offers each task, each of its worktrees as <task>/<repo>, and a
// record from the old layout by its old name.
func TestCompletionNamesAreTasksAndTheirWorktrees(t *testing.T) {
	old := &task.Worktree{Name: "bench", RepoName: "backend", TaskName: "backend/bench"}
	got := namesOf(append(taskMembers(), old))
	want := []string{"ENG-1", "ENG-1/backend", "ENG-1/frontend", "backend/bench"}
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
