package api_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"wisp/apps/wispd/internal/compose"
	"wisp/lib/wire"
)

// GET /v1/config reads config.toml as it is at the request, as a command
// that read it itself did: a renamed key gives its warning, a line with no
// newline, and the tasks folder, ~ being wispd's home; a file that doesn't
// decode gives the decoder's bare error, which the CLI says after "failed
// to load config: ", and no warnings.
func TestConfigReportsWarningsAndErrors(t *testing.T) {
	d := fixture(t)
	path := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("tasks_dir = \"~/elsewhere\"\n[hooks]\nafter-workspace-rename = [\"x\"]\n")
	var got wire.ConfigReport
	if err := d.get(t, d.home, wire.PathConfig, &got); err != nil {
		t.Fatal(err)
	}
	warning := "wisp: config: after-workspace-rename is now after-worktree-rename; rename it in " + path
	if got.TasksDir != filepath.Join(d.home, "elsewhere") || !slices.Equal(got.Warnings, []string{warning}) || got.Error != "" {
		t.Errorf("GET /v1/config = %+v, want the tasks folder %s and the warning %q", got, filepath.Join(d.home, "elsewhere"), warning)
	}

	write("tasks_dir = [\n")
	_, _, decodeErr := compose.ReadConfig(path, d.home)
	if decodeErr == nil {
		t.Fatal("the broken config decodes")
	}
	got = wire.ConfigReport{}
	if err := d.get(t, d.home, wire.PathConfig, &got); err != nil {
		t.Fatal(err)
	}
	if got.Error != decodeErr.Error() || strings.Contains(got.Error, "failed to load config") || got.Warnings != nil || got.TasksDir != "" {
		t.Errorf("GET /v1/config of a broken file = %+v, want only the error %q", got, decodeErr)
	}
}
