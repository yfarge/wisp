package testkit

import (
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/common/testenv"
)

// Main sets the test process up as TestMain did (shell variables unset, a
// tmux socket where no server runs, a failing launchctl and claude first
// on PATH, WISP_FAILED_START_WAIT=0s), runs m, cleans up, and returns the code.
//
// The developer's shell may run under Claude Code, or in tmux. A test
// that reads the actor would then act as an agent (AI_AGENT, a WISP_AGENT
// token), and one that runs tmux in this process would ask the
// developer's tmux server. WISP_TMUX_SOCKET names a socket in a folder of
// its own, where no server runs, so no test reaches it; the Claude that
// runs the tests isn't counted either, as the parent walk stops at the go
// test binary (caller.Decide). XDG_STATE_HOME and WISP_STATE_DIR
// could name the developer's state folder, with its wispd.sock and
// wisp.db. Tests that want any of these set them themselves.
//
// A package's TestMain is os.Exit(testkit.Main(m)).
func Main(m *testing.M) int {
	testenv.UnsetShellVars()
	// A wispd that can't start waits 30 s before it exits; the test build
	// of wisp reads this instead, so tests of one don't wait.
	if err := os.Setenv("WISP_FAILED_START_WAIT", "0s"); err != nil {
		panic(err)
	}
	sockDir, err := os.MkdirTemp("", "wisp-no-tmux-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("WISP_TMUX_SOCKET", filepath.Join(sockDir, "tmux")); err != nil {
		panic(err)
	}
	// A command reaching wispd kicks launchd when none answers. A test that
	// didn't put launchdtest.Fake first on PATH finds this launchctl
	// instead of the real one: wispd isn't installed. A failing claude sits
	// beside it.
	noLaunchd := filepath.Join(sockDir, "bin")
	if err := os.MkdirAll(noLaunchd, 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(noLaunchd, "launchctl"), []byte("#!/bin/sh\nexit 113\n"), 0o755); err != nil {
		panic(err)
	}
	// Nor does any test, or a wispd it starts, find a real Claude: the
	// claude first on PATH fails. A sandbox puts its own before it.
	if err := os.WriteFile(filepath.Join(noLaunchd, "claude"), []byte("#!/bin/sh\necho 'claude: not in a test' >&2\nexit 1\n"), 0o755); err != nil {
		panic(err)
	}
	if err := os.Setenv("PATH", noLaunchd+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		panic(err)
	}
	code := testenv.Run(m)
	os.RemoveAll(sockDir)
	if wispBin != "" {
		os.RemoveAll(filepath.Dir(wispBin))
	}
	return code
}
