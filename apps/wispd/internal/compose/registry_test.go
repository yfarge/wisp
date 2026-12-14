package compose

import (
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-orchestration/archive"
	"wisp/lib/domain-orchestration/remove"
	"wisp/lib/domain-orchestration/rename"
	"wisp/lib/domain-orchestration/resume"
)

// wispd runs add, remove, archive, rename and resume, each at the
// version its command starts.
func TestWorkflowsAreTheOnesWispdRuns(t *testing.T) {
	reg := Workflows(nil, Config{}, Host{Exe: "/bin/wisp"})
	for name, version := range map[string]int{add.Name: add.Version, remove.Name: remove.Version, archive.Name: archive.Version, rename.Name: rename.Version, resume.Name: resume.Version} {
		if _, ok := reg.Get(name, version); !ok {
			t.Errorf("wispd doesn't run %s v%d", name, version)
		}
	}
}

// ReadConfig gives the config's warnings, for a command to say them, and
// logs none.
func TestReadConfigGivesTheWarnings(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := os.WriteFile(path, []byte("bogus = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, warnings, err := ReadConfig(path, home)
	if want := `wisp: warning: unknown config key "bogus"`; err != nil || len(warnings) != 1 || warnings[0] != want {
		t.Errorf("ReadConfig = %q, %v; want [%q]", warnings, err, want)
	}
}
