// Package testenv isolates a test binary from the developer's home folder
// and shell. Run is for TestMain in packages whose tests start tmux
// servers; UnsetShellVars is for TestMain in packages whose tests start a
// wispd or a client of one.
package testenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Run runs the tests with HOME and XDG_CONFIG_HOME set to an empty temp
// folder whose tmux.conf sets @wisp_test_conf to 1, and returns the exit
// code. A tmux server started by a test reads that file, not the developer's
// tmux.conf, which runs wisp's hooks against the real state. The folder is
// removed afterwards.
func Run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "wisp-test-home-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	// Ask go for its paths before HOME changes, and pin them, so go build
	// inside tests still finds its caches and settings.
	out, err := exec.Command("go", "env", "GOCACHE", "GOMODCACHE", "GOPATH", "GOENV").Output()
	if err != nil {
		panic(err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	names := []string{"GOCACHE", "GOMODCACHE", "GOPATH", "GOENV"}
	if len(lines) != len(names) {
		panic("go env printed " + string(out))
	}
	for i, name := range names {
		if err := os.Setenv(name, lines[i]); err != nil {
			panic(err)
		}
	}

	confDir := filepath.Join(dir, "tmux")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "tmux.conf"), []byte("set -g @wisp_test_conf 1\n"), 0o644); err != nil {
		panic(err)
	}
	for _, kv := range [][2]string{{"HOME", dir}, {"XDG_CONFIG_HOME", dir}} {
		if err := os.Setenv(kv[0], kv[1]); err != nil {
			panic(err)
		}
	}
	return m.Run()
}
