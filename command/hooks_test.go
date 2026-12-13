package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/errs"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
	"wisp/skill"
)

const existingSettings = `{
  "model": "opus",
  "hooks": {
    "Stop": [
      {"hooks": [{"type": "command", "command": "say done"}]},
      {"hooks": [{"type": "command", "command": "'/old/ws' hook claude Stop"}]}
    ]
  },
  "cleanupPeriodDays": 180
}`

func hookCommands(t *testing.T, settings []byte, event string) []string {
	t.Helper()
	var s struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(settings, &s); err != nil {
		t.Fatalf("settings don't parse: %v\n%s", err, settings)
	}
	var out []string
	for _, g := range s.Hooks[event] {
		for _, h := range g.Hooks {
			out = append(out, g.Matcher+"|"+h.Command)
		}
	}
	return out
}

func TestInstallHooksAddsOursAndKeepsTheRest(t *testing.T) {
	out, err := installHooks([]byte(existingSettings), "/bin/ws", false)
	if err != nil {
		t.Fatal(err)
	}
	stop := hookCommands(t, out, "Stop")
	if len(stop) != 2 || stop[0] != "|say done" || stop[1] != "|'/bin/ws' hook claude Stop" {
		t.Errorf("Stop hooks = %q", stop)
	}
	if pre := hookCommands(t, out, "PreToolUse"); len(pre) != 1 || pre[0] != "AskUserQuestion|'/bin/ws' hook claude PreToolUse" {
		t.Errorf("PreToolUse hooks = %q", pre)
	}
	for _, ev := range []string{"UserPromptSubmit", "PostToolUse", "PermissionRequest", "Notification", "StopFailure", "SessionStart", "SessionEnd", "CwdChanged"} {
		if len(hookCommands(t, out, ev)) != 1 {
			t.Errorf("%s hooks = %q", ev, hookCommands(t, out, ev))
		}
	}
	s := string(out)
	if strings.Index(s, `"model"`) >= strings.Index(s, `"hooks"`) || strings.Index(s, `"hooks"`) >= strings.Index(s, `"cleanupPeriodDays"`) {
		t.Errorf("top-level key order changed:\n%s", s)
	}

	again, _ := installHooks(out, "/bin/ws", false)
	if string(again) != string(out) {
		t.Error("installing twice changed the settings")
	}
}

func TestInstallHooksRemoveTakesOnlyOurs(t *testing.T) {
	installed, _ := installHooks([]byte(existingSettings), "/bin/ws", false)
	out, err := installHooks(installed, "/bin/ws", true)
	if err != nil {
		t.Fatal(err)
	}
	if stop := hookCommands(t, out, "Stop"); len(stop) != 1 || stop[0] != "|say done" {
		t.Errorf("Stop hooks after remove = %q", stop)
	}
	if strings.Contains(string(out), "hook claude") || strings.Contains(string(out), "PreToolUse") {
		t.Errorf("our hooks or their empty events are left:\n%s", out)
	}
}

func TestInstallHooksIntoEmptySettings(t *testing.T) {
	for _, in := range []string{"", "{}"} {
		out, err := installHooks([]byte(in), "/bin/ws", false)
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if len(hookCommands(t, out, "Stop")) != 1 {
			t.Errorf("%q: no Stop hook in\n%s", in, out)
		}
	}
}

func TestQueueLine(t *testing.T) {
	if got := queueLine(nil); got != "" {
		t.Errorf("empty queue = %q", got)
	}
}

func TestInstallHooksInstallsTheSkill(t *testing.T) {
	configDir := t.TempDir()
	if did, err := installSkill(configDir); err != nil || did != "installed" {
		t.Fatalf("first install: %q, %v", did, err)
	}
	if did, err := installSkill(configDir); err != nil || did != "" {
		t.Errorf("installing it again: %q, %v; want nothing done", did, err)
	}
	path := filepath.Join(configDir, "skills", "wisp", "SKILL.md")
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, skill.Text) {
		t.Fatalf("skill not installed: %v", err)
	}
	// Ours is updated in place.
	if err := os.WriteFile(path, []byte("---\nname: wisp\nmanaged-by: wisp\n---\nold"), 0o644); err != nil {
		t.Fatal(err)
	}
	if did, err := installSkill(configDir); err != nil || did != "updated" {
		t.Errorf("updating it: %q, %v", did, err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, skill.Text) {
		t.Error("a wisp-managed skill was not updated")
	}
	if removed, err := removeSkill(configDir); err != nil || !removed {
		t.Fatalf("removing it: %v, %v", removed, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("--remove left the skill")
	}
}

func TestInstallHooksLeavesASkillThatIsntWisps(t *testing.T) {
	configDir := t.TempDir()
	path := filepath.Join(configDir, "skills", "wisp", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	mine := []byte("---\nname: wisp\n---\nmy own notes\n")
	if err := os.WriteFile(path, mine, 0o644); err != nil {
		t.Fatal(err)
	}
	if did, err := installSkill(configDir); err != nil || did != "" {
		t.Fatalf("installing over another's skill: %q, %v; want nothing done", did, err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, mine) {
		t.Error("overwrote a skill that isn't wisp's")
	}
	if removed, err := removeSkill(configDir); err != nil || removed {
		t.Fatalf("removing another's skill: %v, %v", removed, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("--remove took a skill that isn't wisp's")
	}
}

func TestClaudeConfigDirFollowsTheEnv(t *testing.T) {
	t.Setenv("HOME", "/h")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got, _ := claudeConfigDir(); got != "/h/.claude" {
		t.Errorf("default = %q", got)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "/elsewhere")
	if got, _ := claudeConfigDir(); got != "/elsewhere" {
		t.Errorf("with CLAUDE_CONFIG_DIR = %q", got)
	}
	if got, err := claudeSettingsPath(); err != nil || got != "/elsewhere/settings.json" {
		t.Errorf("settings = %q, %v", got, err)
	}
}

func TestSkillIsOursOnlyByClosedFrontmatter(t *testing.T) {
	for name, text := range map[string]string{
		"in the body":        "---\nname: wisp\n---\nmanaged-by: wisp\n",
		"in the description": "---\nname: wisp\ndescription: says managed-by: wisp\n---\nx\n",
		"never closed":       "---\nname: wisp\nmanaged-by: wisp\nmore text\n",
		"no frontmatter":     "managed-by: wisp\n",
	} {
		if isOurSkill([]byte(text)) {
			t.Errorf("%s: counted as wisp's", name)
		}
	}
	if !isOurSkill(skill.Text) {
		t.Error("the shipped skill isn't recognised as wisp's")
	}
}

// install-hooks says what it did to the skill, even when the settings
// were already up to date.
func TestInstallHooksSaysWhenItUpdatesTheSkill(t *testing.T) {
	s := newSandbox(t, "")
	config := s.path("claude")
	env := []string{"CLAUDE_CONFIG_DIR=" + config}
	out, err := s.wispWith(env, s.home, "install-hooks")
	if err != nil || !strings.Contains(out, "installed the skill") {
		t.Fatalf("first install: %v\n%s", err, out)
	}
	if out, _ := s.wispWith(env, s.home, "install-hooks"); strings.Contains(out, "skill") {
		t.Errorf("nothing changed, yet it said:\n%s", out)
	}
	s.write("claude/skills/wisp/SKILL.md", "---\nname: wisp\nmanaged-by: wisp\n---\nold\n")
	out, err = s.wispWith(env, s.home, "install-hooks")
	if err != nil || !strings.Contains(out, "already up to date") || !strings.Contains(out, "updated the skill") {
		t.Errorf("an old skill with current settings: %v\n%s", err, out)
	}
	out, err = s.wispWith(env, s.home, "install-hooks", "--remove")
	if err != nil || !strings.Contains(out, "removed the skill") {
		t.Errorf("--remove: %v\n%s", err, out)
	}
}

// Claude Code asks whether to trust each new folder, which stops a new
// task's agent before it reads its brief. Trusting the tasks folder once
// covers every task folder inside it.
func TestInstallHooksTrustsTheTasksFolder(t *testing.T) {
	s := newSandbox(t, "")
	config := s.path("claude")
	env := []string{"CLAUDE_CONFIG_DIR=" + config}
	tasks := filepath.Join(s.home, "worktrees")
	s.write("claude/.claude.json", `{
  "numStartups": 12,
  "projects": {
    "/elsewhere": {"hasTrustDialogAccepted": true, "allowedTools": ["Read"]},
    "`+tasks+`": {"lastCost": 1.5, "hasTrustDialogAccepted": false}
  }
}`)
	out, err := s.wispWith(env, s.home, "install-hooks")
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
	if out, _ := s.wispWith(env, s.home, "install-hooks"); strings.Contains(out, "trusts") {
		t.Errorf("already trusted, yet it said:\n%s", out)
	}
}

// installHooksFixture is a HOME, state folder and fake launchctl of the
// test's own, and a wispd of this build on the socket when up is true.
func installHooksFixture(t *testing.T, up bool) *daemonFixture {
	t.Helper()
	f := newDaemonFixture(t, nil)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(f.home, ".claude"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(f.home, "config"))
	if up {
		f.serveVersion(t, thisBuild(4242))
	}
	return f
}

func TestInstallHooksInstallsTheDaemon(t *testing.T) {
	f := installHooksFixture(t, true)
	var err error
	out := stdoutOf(t, func() { err = runInstallHooks(nil, f.reach) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.plist); err != nil {
		t.Errorf("the plist isn't written: %v", err)
	}
	if got, want := f.verbs(), []string{"print", "bootstrap"}; !slices.Equal(got, want) {
		t.Errorf("launchctl calls = %q, want %q", got, want)
	}
	if want := "wisp: wispd is running build " + wire.ThisBuild() + " (pid 4242) on " + f.paths.Socket + "\n"; !strings.HasSuffix(out, want) {
		t.Errorf("stdout doesn't end with the daemon line:\n%s", out)
	}
}

func TestInstallHooksReplacesALoadedDaemon(t *testing.T) {
	f := installHooksFixture(t, true)
	f.launchctl.Queue("print", loadedPrint("/old/wisp", 99), 0) // then not loaded, once booted out
	if err := runInstallHooks(nil, f.reach); err != nil {
		t.Fatal(err)
	}
	if got, want := f.verbs(), []string{"print", "bootout", "print", "bootstrap"}; !slices.Equal(got, want) {
		t.Errorf("launchctl calls = %q, want %q", got, want)
	}
}

func TestInstallHooksRemoveLeavesTheDaemon(t *testing.T) {
	f := installHooksFixture(t, true)
	if err := runInstallHooks([]string{"--remove"}, f.reach); err != nil {
		t.Fatal(err)
	}
	if calls := f.launchctl.Calls(); len(calls) != 0 {
		t.Errorf("--remove ran launchctl: %q", calls)
	}
	if _, err := os.Stat(f.plist); !os.IsNotExist(err) {
		t.Errorf("--remove wrote the plist: %v", err)
	}
}

func TestInstallHooksFailsWhenWispdWontAnswer(t *testing.T) {
	f := installHooksFixture(t, false)
	f.writeLog(t, 3)
	var err error
	errOut := stderrOf(t, func() { err = runInstallHooks(nil, f.reach) })
	var coded *errs.Error
	if !errors.As(err, &coded) || coded.Code != errs.Internal || !coded.Quiet {
		t.Fatalf("err = %v, want a quiet Internal error (exit 1, nothing more printed)", err)
	}
	for _, want := range []string{"wisp: wispd didn't answer within 200ms:", "  line 01\n", "  line 03\n"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	settings, rerr := os.ReadFile(filepath.Join(f.home, ".claude", "settings.json"))
	if rerr != nil || !strings.Contains(string(settings), " hook claude ") {
		t.Errorf("the hooks aren't written: %v\n%s", rerr, settings)
	}
}

// wispd is installed before anything opens the store. With wispd down and a
// database there, linking the tasks' skills would open the store and warn,
// so a warning, or a "linked" line, means linking ran first.
func TestInstallHooksInstallsWispdBeforeLinkingTaskSkills(t *testing.T) {
	f := installHooksFixture(t, false)
	if err := os.MkdirAll(filepath.Dir(sqlite.DefaultPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sqlite.DefaultPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	var out string
	errOut := stderrOf(t, func() { out = stdoutOf(t, func() { err = runInstallHooks(nil, f.reach) }) })
	if err == nil {
		t.Fatal("install-hooks succeeded with no wispd answering")
	}
	if strings.Contains(out, "linked") || strings.Contains(errOut, "not linking") {
		t.Errorf("the skills were linked, or tried, before wispd was installed:\n%s\n%s", out, errOut)
	}
}
