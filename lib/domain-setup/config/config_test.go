package config

import (
	"os"
	"path/filepath"
	"testing"

	pconfig "wisp/lib/domain-platform-config/config"
)

func TestExecIsRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("exec = \"mise exec --\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := pconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Decode(f, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.Exec != "mise exec --" {
		t.Errorf("Exec = %q", s.Exec)
	}
	if f.Undecoded() != nil {
		t.Errorf("Undecoded = %v, want none", f.Undecoded())
	}
}
