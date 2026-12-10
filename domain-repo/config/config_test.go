package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pconfig "wisp/domain-platform-config/config"
)

func decode(t *testing.T, body string) (Section, string) {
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
	return s, path
}

func warnings(s Section, path string) string {
	var buf bytes.Buffer
	s.Warn(&buf, path)
	return buf.String()
}

func TestSetupForIsGlobalThenRepo(t *testing.T) {
	s, _ := decode(t, `
setup = ["echo global"]

[repos."github.com/acme/app"]
setup = ["pnpm install", "pnpm setup:cert"]
`)
	if got := strings.Join(s.SetupFor("github.com/acme/app"), "|"); got != "echo global|pnpm install|pnpm setup:cert" {
		t.Errorf("SetupFor(app) = %q, want global then repo commands", got)
	}
	if got := strings.Join(s.SetupFor("github.com/acme/other"), "|"); got != "echo global" {
		t.Errorf("SetupFor(other) = %q, want only the global command", got)
	}
}

func TestGlobalAndRepoHooksAreRead(t *testing.T) {
	s, _ := decode(t, `
[hooks]
after-worktree-rename = ["./global-rename.sh"]

[repos."github.com/acme/app".hooks]
after-worktree-rename = ["./rename-db.sh", "./rename-cache.sh"]
`)
	if got := s.Hooks["after-worktree-rename"]; len(got) != 1 || got[0] != "./global-rename.sh" {
		t.Errorf("global hooks = %v", got)
	}
	if got := s.RepoHooks("github.com/acme/app")["after-worktree-rename"]; len(got) != 2 || got[0] != "./rename-db.sh" {
		t.Errorf("repo hooks = %v", got)
	}
}

func TestRepoHooksAreARepoOwnHooksOrNone(t *testing.T) {
	s := Section{Repos: map[string]RepoConfig{"github.com/acme/app": {Hooks: map[string][]string{"after-worktree-rename": {"./rename.sh"}}}}}
	if got := s.RepoHooks("github.com/acme/app"); len(got["after-worktree-rename"]) != 1 {
		t.Errorf("RepoHooks(app) = %v", got)
	}
	if got := s.RepoHooks("github.com/acme/other"); got != nil {
		t.Errorf("RepoHooks(other) = %v, want none", got)
	}
}

func TestTeardownForIsGlobalThenRepo(t *testing.T) {
	s, path := decode(t, `
teardown = ["echo global"]

[repos."github.com/acme/app"]
teardown = ["./drop-db.sh", "./drop-cache.sh"]
`)
	if got := strings.Join(s.TeardownFor("github.com/acme/app"), "|"); got != "echo global|./drop-db.sh|./drop-cache.sh" {
		t.Errorf("TeardownFor(app) = %q, want global then repo commands", got)
	}
	if got := strings.Join(s.TeardownFor("github.com/acme/other"), "|"); got != "echo global" {
		t.Errorf("TeardownFor(other) = %q, want only the global command", got)
	}
	if out := warnings(s, path); out != "" {
		t.Errorf("warnings = %q", out)
	}
}

func TestBeforeWorktreeRemoveRunsAsTeardown(t *testing.T) {
	s, path := decode(t, `
[hooks]
before-worktree-remove = ["echo global"]
[repos."github.com/acme/app".hooks]
before-worktree-remove = ["./drop.sh"]
`)
	if got := strings.Join(s.TeardownFor("github.com/acme/app"), "|"); got != "echo global|./drop.sh" {
		t.Errorf("TeardownFor(app) = %q, want global then repo commands", got)
	}
	want := "wisp: config: before-worktree-remove is now teardown; move it to teardown = [...] in " + path + "\n"
	if out := warnings(s, path); out != want {
		t.Errorf("warnings = %q, want one %q", out, want)
	}
}

func TestBeforeWorkspaceRemoveRunsAsTeardown(t *testing.T) {
	s, path := decode(t, `
[repos."github.com/acme/app".hooks]
before-workspace-remove = ["./drop.sh"]
`)
	if got := strings.Join(s.TeardownFor("github.com/acme/app"), "|"); got != "./drop.sh" {
		t.Errorf("TeardownFor(app) = %q, want the old hook's command", got)
	}
	want := "wisp: config: before-workspace-remove is now teardown; move it to teardown = [...] in " + path + "\n"
	if out := warnings(s, path); out != want {
		t.Errorf("warnings = %q, want %q", out, want)
	}
}

// Neither is dropped: teardown runs first, then the old remove hooks, each
// global then repo.
func TestTeardownRunsBeforeTheOldRemoveHooks(t *testing.T) {
	s, path := decode(t, `
teardown = ["global-teardown"]
[hooks]
before-worktree-remove = ["global-old"]
[repos."github.com/acme/app"]
teardown = ["repo-teardown"]
[repos."github.com/acme/app".hooks]
before-worktree-remove = ["repo-old"]
before-workspace-remove = ["repo-older"]
`)
	got := strings.Join(s.TeardownFor("github.com/acme/app"), "|")
	if want := "global-teardown|repo-teardown|global-old|repo-old|repo-older"; got != want {
		t.Errorf("TeardownFor(app) = %q, want %q", got, want)
	}
	out := warnings(s, path)
	for _, old := range []string{"before-worktree-remove", "before-workspace-remove"} {
		want := "wisp: config: " + old + " is now teardown; move it to teardown = [...] in " + path + "\n"
		if strings.Count(out, want) != 1 {
			t.Errorf("want one %q in:\n%s", want, out)
		}
	}
	if strings.Count(out, "\n") != 2 {
		t.Errorf("want two warnings:\n%s", out)
	}
}

func TestAfterWorktreeRenameStillRunsWithoutAWarning(t *testing.T) {
	s, path := decode(t, `
[repos."github.com/acme/app".hooks]
after-worktree-rename = ["./rename.sh"]
`)
	if got := s.RepoHooks("github.com/acme/app")["after-worktree-rename"]; len(got) != 1 || got[0] != "./rename.sh" {
		t.Errorf("repo hooks = %v", got)
	}
	if out := warnings(s, path); out != "" {
		t.Errorf("warnings = %q", out)
	}
}

func TestAfterWorkspaceRenameRunsAsAfterWorktreeRename(t *testing.T) {
	s, path := decode(t, `
[hooks]
after-workspace-rename = ["global"]
[repos."github.com/acme/app".hooks]
after-workspace-rename = ["./rename.sh"]
`)
	if got := s.RepoHooks("github.com/acme/app")["after-worktree-rename"]; len(got) != 1 || got[0] != "./rename.sh" {
		t.Errorf("repo hooks = %v", got)
	}
	if got := s.Hooks["after-worktree-rename"]; len(got) != 1 || got[0] != "global" {
		t.Errorf("global hooks = %v", got)
	}
	want := "wisp: config: after-workspace-rename is now after-worktree-rename; rename it in " + path + "\n"
	if out := warnings(s, path); out != want {
		t.Errorf("warnings = %q, want one %q", out, want)
	}
}

func TestANewHookNameWinsOverTheOldOne(t *testing.T) {
	s, path := decode(t, `
[repos."github.com/acme/app".hooks]
after-workspace-rename = ["old"]
after-worktree-rename = ["new"]
`)
	h := s.RepoHooks("github.com/acme/app")["after-worktree-rename"]
	if len(h) != 1 || h[0] != "new" {
		t.Errorf("hooks = %v, want the new one only", h)
	}
	want := "wisp: config: after-workspace-rename is now after-worktree-rename, and both are set in " + path + "; after-workspace-rename is ignored\n"
	if out := warnings(s, path); out != want {
		t.Errorf("warnings = %q, want %q", out, want)
	}
}

// Every other hook, old or unknown, warns in each section it's in and
// runs nowhere.
func TestADroppedHookNoLongerRuns(t *testing.T) {
	s, path := decode(t, `
[hooks]
after-worktree-create = ["global"]
[repos."github.com/acme/app".hooks]
after-worktree-create = ["npm install"]
before-worktree-remvoe = ["x"]
`)
	if len(s.Hooks) != 0 || len(s.RepoHooks("github.com/acme/app")) != 0 {
		t.Errorf("hooks = %v and %v, want none", s.Hooks, s.RepoHooks("github.com/acme/app"))
	}
	if got := s.TeardownFor("github.com/acme/app"); len(got) != 0 {
		t.Errorf("TeardownFor(app) = %v, want none", got)
	}
	const tail = " no longer runs; wisp runs only setup, teardown and after-worktree-rename\n"
	want := "wisp: config: hook after-worktree-create in [hooks] of " + path + tail +
		"wisp: config: hook after-worktree-create in [repos.github.com/acme/app.hooks] of " + path + tail +
		"wisp: config: hook before-worktree-remvoe in [repos.github.com/acme/app.hooks] of " + path + tail
	if out := warnings(s, path); out != want {
		t.Errorf("warnings =\n%s\nwant\n%s", out, want)
	}
}

func TestNothingSetGivesNothing(t *testing.T) {
	s, path := decode(t, "")
	if s.Setup != nil || s.Teardown != nil || s.Hooks != nil || s.Repos != nil {
		t.Errorf("Section = %+v, want empty", s)
	}
	if out := warnings(s, path); out != "" {
		t.Errorf("warnings = %q", out)
	}
}
