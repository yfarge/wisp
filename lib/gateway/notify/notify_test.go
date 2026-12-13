package notify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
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
	if err := n.Notify(context.Background(), Note{Title: "backend/feat", Message: "needs you (approval)", Pane: "%3"}); err != nil {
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

// A notifier app that hangs is stopped when the context ends, and nothing
// else is tried then: the caller gave up on this note (7b.20 M3). PATH
// holds no terminal-notifier or osascript, so nothing real is posted.
func TestAHungNotifierAppStopsWithItsContext(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS's notifier")
	}
	dir := t.TempDir()
	app := filepath.Join(dir, "wisp-notifier")
	if err := os.WriteFile(app, []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WISP_NOTIFIER_APP", app)
	t.Setenv("PATH", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	err := macOS{}.Notify(ctx, Note{Title: "feat", Message: "done", Pane: "%3"})
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("Notify took %v, want it stopped with its context", took)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Notify = %v, want the context's error", err)
	}
}
