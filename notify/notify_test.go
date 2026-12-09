package notify

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFromEnvOff(t *testing.T) {
	t.Setenv("WISP_NOTIFIER", "off")
	if _, ok := FromEnv().(off); !ok {
		t.Errorf("WISP_NOTIFIER=off gave %T", FromEnv())
	}
}

func TestLogBackendAppendsALine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.log")
	t.Setenv("WISP_NOTIFIER", "log:"+path)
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
		"-title", "backend/feat", "-message", "done", "-group", "wisp-%3",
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

func TestNotifierAppArgsCarryTheMoodAndTheJump(t *testing.T) {
	got := notifierAppArgs(Note{Title: "backend/feat", Message: "done · Fix the test", Pane: "%3", Mood: MoodDone},
		"/opt/tmux", []string{"-L", "x"}, "org.alacritty")
	want := []string{
		"--title", "backend/feat", "--message", "done · Fix the test", "--mood", "done",
		"--group", "wisp-%3", "--activate", "org.alacritty",
		"--run", "/opt/tmux", "-L", "x", "switch-client", "-t", "%3",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("args =\n%q\nwant\n%q", got, want)
	}
}

func TestNotifierAppIsUsedWhenInstalled(t *testing.T) {
	app := filepath.Join(t.TempDir(), "wisp-notifier")
	t.Setenv("WISP_NOTIFIER_APP", app)
	if notifierApp() != "" {
		t.Error("found an app that isn't there")
	}
	if err := os.WriteFile(app, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if notifierApp() != app {
		t.Errorf("notifierApp = %q", notifierApp())
	}
}

// The subtitle (the task's outcome line) reaches every way of posting, and
// a note without one passes no empty flag.
func TestTheSubtitleReachesEveryBackend(t *testing.T) {
	n := Note{Title: "ENG-3768", Subtitle: "Ship the RFC · draft in review", Message: "done · Host function", Pane: "%3"}
	app := notifierAppArgs(n, "/opt/tmux", nil, "")
	if i := indexOf(app, "--subtitle"); i < 0 || app[i+1] != n.Subtitle {
		t.Errorf("notifier app args lack the subtitle: %q", app)
	}
	tn := terminalNotifierArgs(n, "/opt/tmux", nil, "")
	if i := indexOf(tn, "-subtitle"); i < 0 || tn[i+1] != n.Subtitle {
		t.Errorf("terminal-notifier args lack the subtitle: %q", tn)
	}
	if got, want := appleScript(n), `display notification "done · Host function" with title "ENG-3768" subtitle "Ship the RFC · draft in review"`; got != want {
		t.Errorf("script = %s, want %s", got, want)
	}

	n.Subtitle = ""
	if i := indexOf(notifierAppArgs(n, "/opt/tmux", nil, ""), "--subtitle"); i >= 0 {
		t.Error("notifier app got --subtitle with no subtitle")
	}
	if i := indexOf(terminalNotifierArgs(n, "/opt/tmux", nil, ""), "-subtitle"); i >= 0 {
		t.Error("terminal-notifier got -subtitle with no subtitle")
	}
}

func TestTheLogBackendRecordsTheSubtitle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.log")
	t.Setenv("WISP_NOTIFIER", "log:"+path)
	if err := FromEnv().Notify(Note{Title: "feat", Subtitle: "Retire the exclusion", Message: "done", Pane: "%3"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !strings.Contains(string(got), "Retire the exclusion") {
		t.Errorf("log = %q", got)
	}
}

func indexOf(args []string, flag string) int {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return i
		}
	}
	return -1
}
