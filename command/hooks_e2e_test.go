package command

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// install-hooks says what it did to the skill, even when the settings
// were already up to date.
func TestInstallHooksSaysWhenItUpdatesTheSkill(t *testing.T) {
	s := newSandbox(t, "")
	config := s.Path("claude")
	env := []string{"CLAUDE_CONFIG_DIR=" + config}
	out, err := s.WispWith(env, s.Home, "install-hooks")
	if err != nil || !strings.Contains(out, "installed the skill") {
		t.Fatalf("first install: %v\n%s", err, out)
	}
	if out, _ := s.WispWith(env, s.Home, "install-hooks"); strings.Contains(out, "skill") {
		t.Errorf("nothing changed, yet it said:\n%s", out)
	}
	s.Write("claude/skills/wisp/SKILL.md", "---\nname: wisp\nmanaged-by: wisp\n---\nold\n")
	out, err = s.WispWith(env, s.Home, "install-hooks")
	if err != nil || !strings.Contains(out, "already up to date") || !strings.Contains(out, "updated the skill") {
		t.Errorf("an old skill with current settings: %v\n%s", err, out)
	}
	out, err = s.WispWith(env, s.Home, "install-hooks", "--remove")
	if err != nil || !strings.Contains(out, "removed the skill") {
		t.Errorf("--remove: %v\n%s", err, out)
	}
}

// Claude Code asks whether to trust each new folder, which stops a new
// task's agent before it reads its brief. Trusting the tasks folder once
// covers every task folder inside it.
func TestInstallHooksTrustsTheTasksFolder(t *testing.T) {
	s := newSandbox(t, "")
	config := s.Path("claude")
	env := []string{"CLAUDE_CONFIG_DIR=" + config}
	tasks := filepath.Join(s.Home, "worktrees")
	s.Write("claude/.claude.json", `{
  "numStartups": 12,
  "projects": {
    "/elsewhere": {"hasTrustDialogAccepted": true, "allowedTools": ["Read"]},
    "`+tasks+`": {"lastCost": 1.5, "hasTrustDialogAccepted": false}
  }
}`)
	out, err := s.WispWith(env, s.Home, "install-hooks")
	if err != nil || !strings.Contains(out, "trusts "+tasks) {
		t.Fatalf("install-hooks: %v\n%s", err, out)
	}
	var got struct {
		NumStartups int                                   `json:"numStartups"`
		Projects    map[string]map[string]json.RawMessage `json:"projects"`
	}
	raw, err := os.ReadFile(filepath.Join(config, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	if string(got.Projects[tasks]["hasTrustDialogAccepted"]) != "true" {
		t.Errorf("the tasks folder isn't trusted:\n%s", raw)
	}
	compact := func(r json.RawMessage) string {
		var b bytes.Buffer
		_ = json.Compact(&b, r)
		return b.String()
	}
	if compact(got.Projects[tasks]["lastCost"]) != "1.5" || got.NumStartups != 12 ||
		compact(got.Projects["/elsewhere"]["allowedTools"]) != `["Read"]` {
		t.Errorf("other settings were lost:\n%s", raw)
	}
	if out, _ := s.WispWith(env, s.Home, "install-hooks"); strings.Contains(out, "trusts") {
		t.Errorf("already trusted, yet it said:\n%s", out)
	}
}
