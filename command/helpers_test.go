package command

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/gateway/sqlite"
)

// The helpers return their errors; none exits the process, so this test
// binary lives to check them.

func TestOpenStoreReturnsItsError(t *testing.T) {
	isolatedState(t)
	file := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", file) // a file, where the state folder goes
	st, err := openStore()
	if err == nil {
		if st != nil {
			st.Close()
		}
		t.Fatal("openStore() with a file for its state folder: no error, want one")
	}
}

func TestLoadConfigSaysWhatFailed(t *testing.T) {
	// Not isolatedState: its wispd wouldn't start on this config.
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".config", "wisp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config", "wisp", "config.toml"), []byte("this isn't toml"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := loadConfig()
	if err == nil {
		t.Fatal("loadConfig() of a config that isn't TOML: no error, want one")
	}
	if !strings.HasPrefix(err.Error(), "failed to load config: ") {
		t.Errorf("error %q, want it to start failed to load config: ", err)
	}
	if errors.Unwrap(err) == nil {
		t.Errorf("error %q doesn't wrap the config's own error", err)
	}
}

func TestIsRepoNameReturnsItsError(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if _, err := isRepoName(st, "backend"); err == nil || !strings.Contains(err.Error(), "sql: database is closed") {
		t.Errorf("isRepoName on a closed store: %v, want sql: database is closed", err)
	}
}
