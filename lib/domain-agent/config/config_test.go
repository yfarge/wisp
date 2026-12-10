package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	pconfig "wisp/lib/domain-platform-config/config"
)

func allow(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if body != "" {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f, err := pconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Decode(f, "")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(s.Restore.Allow, ",")
}

func TestRestoreAllowDefaultsToClaudeAndOmp(t *testing.T) {
	if got := allow(t, ""); got != "claude,omp" {
		t.Errorf("default allow = %q", got)
	}
	// A [restore] table without allow keeps the default.
	if got := allow(t, "[restore]\n"); got != "claude,omp" {
		t.Errorf("empty [restore] allow = %q, want the default kept", got)
	}
	if got := allow(t, "[restore]\nallow = [\"claude\", \"aider\"]\n"); got != "claude,aider" {
		t.Errorf("configured allow = %q", got)
	}
	if got := allow(t, "[restore]\nallow = [\"aider\"]\n"); got != "aider" {
		t.Errorf("a shorter allow list = %q, want just aider", got)
	}
}
