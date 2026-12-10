package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	pconfig "wisp/lib/domain-platform-config/config"
)

func decode(t *testing.T, body string) Section {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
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
	return s
}

func TestNoWindowsGivesTheDefaults(t *testing.T) {
	s := decode(t, "")
	if !reflect.DeepEqual(s.Windows, DefaultWindows()) || len(s.Windows) != 3 {
		t.Errorf("Windows = %+v", s.Windows)
	}
}

func TestConfiguredWindowsReplaceTheDefaultsWhole(t *testing.T) {
	s := decode(t, "[[windows]]\nname = \"claude\"\n\n[[windows]]\nname = \"shell\"\n")
	if len(s.Windows) != 2 {
		t.Fatalf("windows = %+v, want 2", s.Windows)
	}
	for _, w := range s.Windows {
		if w.Command != "" {
			t.Errorf("window %q got command %q from the defaults", w.Name, w.Command)
		}
	}
}

func TestWaitForSetupIsRead(t *testing.T) {
	s := decode(t, "[[windows]]\nname = \"server\"\ncommand = \"pnpm dev\"\nwait_for_setup = true\n")
	if len(s.Windows) != 1 || !s.Windows[0].WaitForSetup {
		t.Errorf("windows = %+v", s.Windows)
	}
}

// The toml decoder matches a key to its field without regard to case, so
// Windows fills the slice, but only the exact key counts as defined: the
// defaults replace it, as they did when the whole file was decoded at once.
func TestWindowsKeyInOtherCaseGivesTheDefaults(t *testing.T) {
	s := decode(t, "[[Windows]]\nname = \"x\"\n")
	if !reflect.DeepEqual(s.Windows, DefaultWindows()) {
		t.Errorf("Windows = %+v, want the defaults", s.Windows)
	}
}
