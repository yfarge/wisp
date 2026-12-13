package launchd_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/gateway/launchd"
)

func goldenJob() launchd.Job {
	return launchd.Job{
		Label:   launchd.Label,
		Program: "/Users/me/.local/bin/wisp",
		Args:    []string{"_daemon"},
		Env: map[string]string{
			"XDG_STATE_HOME":       "/Users/me/state",
			"PATH":                 "/usr/bin:/bin",
			"WISP_TMUX_SOCKET":     "wisp-test",
			"CLAUDE_CONFIG_DIR":    "/Users/me/.claude-work",
			"WISP_NOTIFIER":        "off",
			"WISP_NOTIFIER_APP":    "/Applications/notifier.app",
			"__CFBundleIdentifier": "com.example.terminal",
		},
		LogPath: "/Users/me/state/wisp/logs/wispd.log",
	}
}

func TestPlistMatchesTheGoldenFile(t *testing.T) {
	got, err := launchd.Plist(goldenJob())
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "dev.wisp.daemon.plist"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("plist differs from golden file:\n%s", got)
	}
}

func TestPlistEscapesPathsAndValues(t *testing.T) {
	j := goldenJob()
	j.Program = `/Users/a&b/<x>/"wisp"`
	j.Env = map[string]string{"PATH": `a&b:<c>:"d"`}
	got, err := launchd.Plist(j)
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	for _, want := range []string{"a&amp;b", "&lt;x&gt;", "&#34;wisp&#34;", "a&amp;b:&lt;c&gt;:&#34;d&#34;"} {
		if !strings.Contains(s, want) {
			t.Errorf("plist missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "<x>") {
		t.Errorf("unescaped < in plist:\n%s", s)
	}
}

func TestPlistRefusesARelativeProgram(t *testing.T) {
	j := goldenJob()
	j.Program = "wisp"
	if _, err := launchd.Plist(j); err == nil {
		t.Fatal("want an error for a relative program")
	}
}

func TestPlistPassesPlutil(t *testing.T) {
	plutil, err := exec.LookPath("plutil")
	if err != nil {
		t.Skip("plutil not on PATH")
	}
	j := goldenJob()
	j.Env["PATH"] = `a&b:<c>`
	b, err := launchd.Plist(j)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "x.plist")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(plutil, "-lint", p).CombinedOutput(); err != nil {
		t.Fatalf("plutil -lint: %v\n%s", err, out)
	}
}
