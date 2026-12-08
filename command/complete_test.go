package command

import (
	"reflect"
	"testing"
)

func TestCompleteOffersCommandsThenNames(t *testing.T) {
	names := []string{"ENG-1", "backend/ENG-1", "backend/bench", "bench"}
	cases := []struct {
		line string
		want []string
	}{
		{"wisp ", completeCommands},
		{"ws re", []string{"remove", "rename", "resume"}},
		{"wisp resume ", names},
		{"wisp resume b", []string{"backend/ENG-1", "backend/bench", "bench"}},
		{"ws -v archive CO", []string{"ENG-1"}},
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
	}
	for _, c := range cases {
		if got := complete(c.line, names); !reflect.DeepEqual(got, c.want) {
			t.Errorf("complete(%q) = %q, want %q", c.line, got, c.want)
		}
	}
}

func TestCompletionScriptCompletesBothNames(t *testing.T) {
	got := completionScript("zsh", "/u/bin/wisp")
	want := "autoload -U +X bashcompinit && bashcompinit && complete -C '/u/bin/wisp' wisp ws\n"
	if got != want {
		t.Errorf("script = %q, want %q", got, want)
	}
}
