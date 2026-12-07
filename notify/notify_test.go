package notify

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFromEnvOff(t *testing.T) {
	t.Setenv("WS_NOTIFIER", "off")
	if _, ok := FromEnv().(off); !ok {
		t.Errorf("WS_NOTIFIER=off gave %T", FromEnv())
	}
}

func TestLogBackendAppendsALine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.log")
	t.Setenv("WS_NOTIFIER", "log:"+path)
	n := FromEnv()
	if err := n.Notify(Note{Title: "backend/feat", Message: "needs you (approval)", Pane: "%3"}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if !strings.Contains(string(got), "backend/feat") || !strings.Contains(string(got), "%3") {
		t.Errorf("log = %q", got)
	}
}

func TestTerminalNotifierArgsJumpToThePane(t *testing.T) {
	got := terminalNotifierArgs(Note{Title: "backend/feat", Message: "done", Pane: "%3"}, "/opt/tmux", []string{"-L", "x"}, "com.mitchellh.ghostty")
	want := []string{
		"-title", "backend/feat", "-message", "done", "-group", "ws-%3",
		"-execute", "'/opt/tmux' -L 'x' switch-client -t '%3'",
		"-activate", "com.mitchellh.ghostty",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("args =\n%q\nwant\n%q", got, want)
	}
}

func TestAppleScriptQuotesTheText(t *testing.T) {
	got := appleScript(Note{Title: `say "hi"`, Message: `a\b`})
	want := `display notification "a\\b" with title "say \"hi\""`
	if got != want {
		t.Errorf("script = %s, want %s", got, want)
	}
}
