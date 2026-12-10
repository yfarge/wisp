package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pconfig "wisp/lib/domain-platform-config/config"
)

func decode(t *testing.T, home, body string) Section {
	t.Helper()
	path := filepath.Join(home, "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := pconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Decode(f, home)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTasksDirDefaultsUnderDotWisp(t *testing.T) {
	home := t.TempDir()
	f, err := pconfig.Load(filepath.Join(home, "none.toml"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := Decode(f, home)
	if err != nil {
		t.Fatal(err)
	}
	if s.TasksDir != filepath.Join(home, ".wisp", "tasks") {
		t.Errorf("TasksDir = %q", s.TasksDir)
	}
}

func TestTasksDirIsRead(t *testing.T) {
	home := t.TempDir()
	s := decode(t, home, "tasks_dir = \"~/work\"\n")
	if s.TasksDir != filepath.Join(home, "work") {
		t.Errorf("TasksDir = %q", s.TasksDir)
	}
}

func TestTaskSettingsIsReadWithTheHomeExpanded(t *testing.T) {
	home := t.TempDir()
	s := decode(t, home, "[task]\nsettings = \"~/work/.claude/settings.json\"\n")
	if s.Task.Settings != filepath.Join(home, "work/.claude/settings.json") {
		t.Errorf("Settings = %q", s.Task.Settings)
	}
}

func TestClaudeSettingsIsIgnoredWithAWarning(t *testing.T) {
	home := t.TempDir()
	s := decode(t, home, "[task]\nclaude_settings = \"~/work/.claude/settings.json\"\n")
	if s.Task.Settings != "" {
		t.Errorf("Settings = %q, want empty", s.Task.Settings)
	}
	var buf bytes.Buffer
	s.WarnIgnored(&buf)
	out := buf.String()
	if !strings.Contains(out, "claude_settings") || !strings.Contains(out, "[task] settings") {
		t.Errorf("warning = %q, want it to name claude_settings and [task] settings", out)
	}

	buf.Reset()
	decode(t, home, "[task]\nsettings = \"x\"\n").WarnIgnored(&buf)
	if buf.Len() != 0 {
		t.Errorf("warned without claude_settings: %q", buf.String())
	}
}
