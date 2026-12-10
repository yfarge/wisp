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
after-worktree-create = ["git config user.email 'work@me.com'"]

[repos."github.com/acme/app".hooks]
after-worktree-create = ["npm install", "cp .env.example .env"]
`)
	if got := s.Hooks["after-worktree-create"]; len(got) != 1 || got[0] != "git config user.email 'work@me.com'" {
		t.Errorf("global hooks = %v", got)
	}
	if got := s.RepoHooks("github.com/acme/app")["after-worktree-create"]; len(got) != 2 || got[0] != "npm install" {
		t.Errorf("repo hooks = %v", got)
	}
}

func TestRepoHooksAreARepoOwnHooksOrNone(t *testing.T) {
	s := Section{Repos: map[string]RepoConfig{"github.com/acme/app": {Hooks: map[string][]string{"before-worktree-remove": {"./drop.sh"}}}}}
	if got := s.RepoHooks("github.com/acme/app"); len(got["before-worktree-remove"]) != 1 {
		t.Errorf("RepoHooks(app) = %v", got)
	}
	if got := s.RepoHooks("github.com/acme/other"); got != nil {
		t.Errorf("RepoHooks(other) = %v, want none", got)
	}
}

func TestNothingSetGivesNothing(t *testing.T) {
	s, path := decode(t, "")
	if s.Setup != nil || s.Hooks != nil || s.Repos != nil {
		t.Errorf("Section = %+v, want empty", s)
	}
	if out := warnings(s, path); out != "" {
		t.Errorf("warnings = %q", out)
	}
}

func TestAnOldHookNameStillRunsItsHookAndWarnsOnce(t *testing.T) {
	s, path := decode(t, `
[hooks]
before-workspace-remove = ["echo global"]
[repos."github.com/acme/app".hooks]
before-workspace-remove = ["./drop.sh"]
after-workspace-create = ["./up.sh"]
after-workspace-remove = ["a"]
before-workspace-create = ["b"]
after-workspace-rename = ["c"]
`)
	h := s.RepoHooks("github.com/acme/app")
	if len(h["before-worktree-remove"]) != 1 || h["before-worktree-remove"][0] != "./drop.sh" ||
		h["after-worktree-ready"][0] != "./up.sh" || h["after-worktree-remove"][0] != "a" ||
		h["before-worktree-create"][0] != "b" || h["after-worktree-rename"][0] != "c" {
		t.Errorf("repo hooks = %v", h)
	}
	if len(s.Hooks["before-worktree-remove"]) != 1 {
		t.Errorf("global hooks = %v", s.Hooks)
	}
	out := warnings(s, path)
	want := "wisp: config: before-workspace-remove is now before-worktree-remove; rename it in " + path
	if strings.Count(out, want) != 1 {
		t.Errorf("want one %q in:\n%s", want, out)
	}
	if !strings.Contains(out, "after-workspace-create is now after-worktree-ready") {
		t.Errorf("no warning for after-workspace-create:\n%s", out)
	}
}

func TestANewHookNameWinsOverTheOldOne(t *testing.T) {
	s, path := decode(t, `
[repos."github.com/acme/app".hooks]
before-workspace-remove = ["old"]
before-worktree-remove = ["new"]
`)
	h := s.RepoHooks("github.com/acme/app")["before-worktree-remove"]
	if len(h) != 1 || h[0] != "new" {
		t.Errorf("hooks = %v, want the new one only", h)
	}
	want := "wisp: config: before-workspace-remove is now before-worktree-remove, and both are set in " + path + "; before-workspace-remove is ignored\n"
	if out := warnings(s, path); out != want {
		t.Errorf("warnings = %q, want %q", out, want)
	}
}

func TestAnUnknownHookKeyWarns(t *testing.T) {
	s, path := decode(t, `
[repos."github.com/acme/app".hooks]
before-worktree-remvoe = ["x"]
`)
	want := "wisp: config: unknown hook before-worktree-remvoe in [repos.github.com/acme/app.hooks] of " + path + "; it never runs\n"
	if out := warnings(s, path); out != want {
		t.Errorf("warnings = %q, want %q", out, want)
	}
}
