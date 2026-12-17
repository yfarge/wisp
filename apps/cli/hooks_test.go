package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"wisp/apps/cli/skill"
	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/common/errs"
	"wisp/lib/testkit"
	"wisp/lib/wire"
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
	if err := os.MkdirAll(filepath.Dir(f.paths.DB), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.paths.DB, nil, 0o600); err != nil {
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

// wispdWarnings is a config.toml with two warnings, an unknown key and a
// renamed one, and the lines wisp says for them, a line each, in order.
func wispdWarnings(home string) (toml, lines string) {
	path := filepath.Join(home, ".config", "wisp", "config.toml")
	toml = fmt.Sprintf("tasks_dir = %q\nbogus = 1\n[hooks]\nafter-workspace-rename = [\"x\"]\n", filepath.Join(home, "tasks"))
	lines = "wisp: warning: unknown config key \"bogus\"\n" +
		"wisp: config: after-workspace-rename is now after-worktree-rename; rename it in " + path + "\n"
	return toml, lines
}

// installedLines are install-hooks' lines for the settings, the skill and
// the trust of the folder trusted ("" for no trust line), in a fixture's
// empty Claude folder, and wispd's two lines, for a wispd of pid.
func installedLines(f *daemonFixture, trusted string, pid int) (settings, wispd string) {
	claudeDir := filepath.Join(f.home, ".claude")
	settings = "wisp: installed the status hooks in " + filepath.Join(claudeDir, "settings.json") + "\n" +
		"wisp: installed the skill in " + skillPath(claudeDir) + "\n"
	if trusted != "" {
		settings += "wisp: Claude Code now trusts " + trusted + ", so new tasks' agents start without the trust prompt\n"
	}
	wispd = "wisp: installed wispd's launch agent at " + f.plist + "\n" +
		fmt.Sprintf("wisp: wispd is running build %s (pid %d) on %s\n", wire.ThisBuild(), pid, f.paths.Socket)
	return settings, wispd
}

// trusts reports whether Claude Code's state file in the fixture's Claude
// folder trusts dir.
func trusts(t *testing.T, f *daemonFixture, dir string) bool {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.home, ".claude", ".claude.json"))
	if os.IsNotExist(err) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Projects map[string]struct {
			Trusted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(b, &state); err != nil {
		t.Fatal(err)
	}
	return state.Projects[dir].Trusted
}

// withWispd is installHooksFixture with config.toml holding toml(HOME)
// and a wispd of the test build answering on it before install-hooks
// runs.
func withWispd(t *testing.T, toml func(home string) string) (*daemonFixture, *testkit.DaemonProc) {
	t.Helper()
	testkit.Wisp(t) // before HOME moves: go build keeps its caches under HOME
	f := installHooksFixture(t, false)
	writeConfig(t, f.home, toml(f.home))
	d := testkit.StartDaemon(t, testkit.WispdEnv(f.home, f.state))
	testkit.WaitHealthy(t, f.paths.Socket)
	return f, d
}

// install-hooks trusts the tasks folder wispd's config names: this
// process's HOME holds no config.toml, so only wispd's read, with its
// home for ~, names elsewhere.
func TestInstallHooksTrustsTheTasksFolderWispdNames(t *testing.T) {
	f, _ := withWispd(t, func(string) string { return "tasks_dir = \"~/elsewhere\"\n" })
	t.Setenv("HOME", t.TempDir())
	var err error
	outputOf(t, func() { err = runInstallHooks(nil, f.reach) })
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(f.home, "elsewhere"); !trusts(t, f, want) {
		t.Errorf("Claude Code doesn't trust %s", want)
	}
}

// With wispd answering before it runs, install-hooks says what it always
// has, in the same order: the config's warnings as it reads the config,
// then the settings, the skill and the trust, then wispd's lines.
func TestInstallHooksKeepsItsOrderWithWispdUp(t *testing.T) {
	f, d := withWispd(t, func(home string) string { toml, _ := wispdWarnings(home); return toml })
	_, warnings := wispdWarnings(f.home)
	var err error
	out := outputOf(t, func() { err = runInstallHooks(nil, f.reach) })
	if err != nil {
		t.Fatal(err)
	}
	settings, wispd := installedLines(f, filepath.Join(f.home, "tasks"), d.Pid())
	if want := warnings + settings + wispd; out != want {
		t.Errorf("install-hooks wrote\n%s\nwant\n%s", out, want)
	}
}

// On a first install, with no wispd answering until install-hooks starts
// it, the tasks folder is trusted through wispd once it answers: the
// config's warnings and the trust line follow wispd's lines (Decision 22).
func TestAFirstInstallTrustsAfterWispdStarts(t *testing.T) {
	testkit.Wisp(t)
	f := installHooksFixture(t, false)
	toml, warnings := wispdWarnings(f.home)
	writeConfig(t, f.home, toml)
	release := f.launchctl.Hold("bootstrap")

	// install-hooks runs while launchd holds its bootstrap; wispd starts,
	// as launchd would start it, before the bootstrap returns.
	file, err := os.Create(filepath.Join(t.TempDir(), "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	oldOut, oldErr := os.Stdout, os.Stderr
	restore := func() { os.Stdout, os.Stderr = oldOut, oldErr }
	t.Cleanup(restore) // a fatal failure below still prints its message
	os.Stdout, os.Stderr = file, file
	done := make(chan error, 1)
	go func() { done <- runInstallHooks(nil, f.reach) }()
	f.launchctl.WaitCalls(2)
	if got := f.verbs(); !slices.Equal(got, []string{"print", "bootstrap"}) {
		release()
		runErr := <-done
		restore()
		t.Fatalf("launchctl calls = %q (install-hooks: %v), want print, then the held bootstrap", got, runErr)
	}
	d := testkit.StartDaemon(t, testkit.WispdEnv(f.home, f.state))
	testkit.WaitHealthy(t, f.paths.Socket)
	release()
	runErr := <-done
	restore()
	if runErr != nil {
		t.Fatal(runErr)
	}
	out, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	tasks := filepath.Join(f.home, "tasks")
	settings, wispd := installedLines(f, "", d.Pid())
	trust := "wisp: Claude Code now trusts " + tasks + ", so new tasks' agents start without the trust prompt\n"
	if want := settings + wispd + warnings + trust; string(out) != want {
		t.Errorf("install-hooks wrote\n%s\nwant\n%s", out, want)
	}
	if !trusts(t, f, tasks) {
		t.Errorf("Claude Code doesn't trust %s", tasks)
	}
}

// When wispd can't be installed, install-hooks still writes the settings
// and fails as it always has, but doesn't trust the tasks folder, nor say
// the config's warnings: only wispd reads the config (Decision 22).
func TestInstallHooksWithWispdDownWarnsAndWritesSettings(t *testing.T) {
	f := installHooksFixture(t, false) // launchd never starts wispd
	toml, _ := wispdWarnings(f.home)
	writeConfig(t, f.home, toml)
	f.writeLog(t, 3)
	var err error
	out := outputOf(t, func() { err = runInstallHooks(nil, f.reach) })
	var coded *errs.Error
	if !errors.As(err, &coded) || coded.Code != errs.Internal || !coded.Quiet {
		t.Fatalf("err = %v, want a quiet Internal error (exit 1, nothing more printed)", err)
	}
	settings, _ := installedLines(f, "", 0)
	want := settings + "wisp: installed wispd's launch agent at " + f.plist + "\n" +
		"wisp: wispd didn't answer within 200ms: "
	if !strings.HasPrefix(out, want) || !strings.HasSuffix(out, "  line 01\n  line 02\n  line 03\n") {
		t.Errorf("install-hooks wrote\n%s\nwant it to start\n%s\nand end with the log's lines", out, want)
	}
	if strings.Contains(out, "bogus") || strings.Contains(out, "trusts") {
		t.Errorf("install-hooks said the config's warnings or trust with wispd down:\n%s", out)
	}
	if tasks := filepath.Join(f.home, "tasks"); trusts(t, f, tasks) {
		t.Errorf("Claude Code trusts %s, with wispd down", tasks)
	}
	if settings, err := os.ReadFile(filepath.Join(f.home, ".claude", "settings.json")); err != nil || !strings.Contains(string(settings), " hook claude ") {
		t.Errorf("the hooks aren't written: %v\n%s", err, settings)
	}
}

// serveUpgrade is a wispd of an older build on the fixture's socket: it
// answers health and its version, but has no GET /v1/config. Asked to
// restart, it becomes this build, which answers the config with
// report, and no tasks. before and after count the config reads before
// the restart and after it.
func (f *daemonFixture) serveUpgrade(t *testing.T, report wire.ConfigReport) (before, after *atomic.Int32) {
	t.Helper()
	before, after, _ = f.serveUpgradeLinking(t, report, nil)
	return before, after
}

// serveUpgradeLinking is serveUpgrade, with POST /v1/skills/link answered
// by link once restarted (no tasks linked when nil), and 404 before, as a
// wispd without the route does. oldLinks counts the link calls
// before the restart.
func (f *daemonFixture) serveUpgradeLinking(t *testing.T, report wire.ConfigReport, link func(w http.ResponseWriter)) (before, after, oldLinks *atomic.Int32) {
	t.Helper()
	before, after, oldLinks = new(atomic.Int32), new(atomic.Int32), new(atomic.Int32)
	var restarted atomic.Bool
	if err := os.MkdirAll(filepath.Dir(f.paths.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", f.paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		switch {
		case r.URL.Path == wire.PathHealth:
			reply(wire.Health{OK: true})
		case r.URL.Path == wire.PathVersion:
			v := thisBuild(4242)
			if !restarted.Load() {
				v.Build = "oldbuild"
			}
			w.Header().Set(wire.HeaderBuild, v.Build)
			reply(v)
		case r.Method == http.MethodPost && r.URL.Path == wire.PathRestart:
			restarted.Store(true)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte("{}\n"))
		case r.URL.Path == wire.PathConfig && !restarted.Load():
			before.Add(1)
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Path == wire.PathConfig:
			after.Add(1)
			reply(report)
		case r.URL.Path == wire.PathTasks && restarted.Load():
			reply(wire.Tasks{Tasks: []wire.Task{}})
		case r.Method == http.MethodPost && r.URL.Path == wire.PathLinkSkills && restarted.Load():
			if link == nil {
				reply(wire.SkillsLinked{Tasks: []wire.LinkedSkills{}})
				return
			}
			link(w)
		case r.Method == http.MethodPost && r.URL.Path == wire.PathLinkSkills && !restarted.Load():
			oldLinks.Add(1)
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return before, after, oldLinks
}

// On the upgrade to a build with GET /v1/config, the older wispd running
// answers health but not the config. install-hooks then reads the config
// again once installDaemon has restarted wispd as this build: the
// config's warnings and the trust line follow wispd's lines, as on a
// first install (Decision 22), and the folder is trusted.
func TestAnUpgradeTrustsAfterWispdRestarts(t *testing.T) {
	f := installHooksFixture(t, false)
	tasks := filepath.Join(f.home, "tasks")
	warning := "wisp: warning: unknown config key \"bogus\""
	before, after := f.serveUpgrade(t, wire.ConfigReport{TasksDir: tasks, Warnings: []string{warning}})
	// Install's own look finds nothing loaded; after the bootstrap, launchd runs this wisp.
	f.launchctl.Queue("print", "", 113)
	f.launchctl.Answer("print", loadedPrint(f.self, 4242), 0)

	var err error
	out := outputOf(t, func() { err = runInstallHooks(nil, f.reach) })
	if err != nil {
		t.Fatal(err)
	}
	if before.Load() != 1 || after.Load() != 1 {
		t.Errorf("config reads: %d of the old build, %d of the new; want 1 and 1", before.Load(), after.Load())
	}
	settings, wispd := installedLines(f, "", 4242)
	trust := "wisp: Claude Code now trusts " + tasks + ", so new tasks' agents start without the trust prompt\n"
	if want := settings + wispd + warning + "\n" + trust; out != want {
		t.Errorf("install-hooks wrote\n%s\nwant\n%s", out, want)
	}
	if !trusts(t, f, tasks) {
		t.Errorf("Claude Code doesn't trust %s", tasks)
	}
}

// install-hooks has wispd link the skills (POST /v1/skills/link) and says
// what it did as before: each task's warnings on stderr, then, on stdout,
// the task's "linked" line, tasks in the order wispd gave them.
func TestInstallHooksSaysWhichTasksGotSkills(t *testing.T) {
	f := installHooksFixture(t, false)
	tasks := filepath.Join(f.home, "tasks")
	f.serveUpgradeLinking(t, wire.ConfigReport{TasksDir: tasks}, func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(wire.SkillsLinked{Tasks: []wire.LinkedSkills{
			{Name: "feat-x", Linked: 1, Changed: true, Warnings: []string{"wisp: skill psql in frontend isn't linked: backend has one by that name"}},
			{Name: "other", Linked: 2, Changed: true},
			{Name: "gone", Linked: 0, Changed: true},
			{Name: "clash", Linked: 3, Warnings: []string{"wisp: warning: reading x"}},
		}})
	})
	f.launchctl.Queue("print", "", 113)
	f.launchctl.Answer("print", loadedPrint(f.self, 4242), 0)

	var err error
	out := outputOf(t, func() { err = runInstallHooks(nil, f.reach) })
	if err != nil {
		t.Fatal(err)
	}
	settings, wispd := installedLines(f, "", 4242)
	trust := "wisp: Claude Code now trusts " + tasks + ", so new tasks' agents start without the trust prompt\n"
	want := settings + wispd + trust +
		"wisp: skill psql in frontend isn't linked: backend has one by that name\n" +
		"wisp: linked 1 skill in feat-x\n" +
		"wisp: linked 2 skills in other\n" +
		"wisp: linked 0 skills in gone\n" +
		"wisp: warning: reading x\n"
	if out != want {
		t.Errorf("install-hooks wrote\n%s\nwant\n%s", out, want)
	}
}

// When wispd refuses to link the skills, install-hooks warns and carries
// on, as it did when it couldn't read the tasks.
func TestInstallHooksSaysWhenItCantLinkSkills(t *testing.T) {
	f := installHooksFixture(t, false)
	tasks := filepath.Join(f.home, "tasks")
	f.serveUpgradeLinking(t, wire.ConfigReport{TasksDir: tasks}, func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(wire.Error{Code: string(errs.Internal), Message: "the store is locked"})
	})
	f.launchctl.Queue("print", "", 113)
	f.launchctl.Answer("print", loadedPrint(f.self, 4242), 0)

	var err error
	out := outputOf(t, func() { err = runInstallHooks(nil, f.reach) })
	if err != nil {
		t.Fatal(err)
	}
	if want := "wisp: warning: not linking the tasks' skills: the store is locked\n"; !strings.HasSuffix(out, want) {
		t.Errorf("install-hooks wrote\n%s\nwant it to end with %q", out, want)
	}
	if strings.Contains(out, "linked") {
		t.Errorf("install-hooks said it linked skills:\n%s", out)
	}
}

// On the upgrade to a build with POST /v1/skills/link, the older wispd
// running answers 404; install-hooks restarts it first (installDaemon),
// then asks the new one, so the skills are linked and nothing is warned.
func TestAnUpgradeLinksSkillsAfterWispdRestarts(t *testing.T) {
	f := installHooksFixture(t, false)
	tasks := filepath.Join(f.home, "tasks")
	_, _, oldLinks := f.serveUpgradeLinking(t, wire.ConfigReport{TasksDir: tasks}, func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(wire.SkillsLinked{Tasks: []wire.LinkedSkills{{Name: "feat-x", Linked: 1, Changed: true}}})
	})
	f.launchctl.Queue("print", "", 113)
	f.launchctl.Answer("print", loadedPrint(f.self, 4242), 0)

	var err error
	out := outputOf(t, func() { err = runInstallHooks(nil, f.reach) })
	if err != nil {
		t.Fatal(err)
	}
	if oldLinks.Load() != 0 {
		t.Errorf("%d links were asked of the old build, want none", oldLinks.Load())
	}
	if !strings.HasSuffix(out, "wisp: linked 1 skill in feat-x\n") || strings.Contains(out, "not linking") {
		t.Errorf("install-hooks wrote\n%s\nwant it to end with the linked line, and no warning", out)
	}
}

// trustEarly's read of the config only decides whether install-hooks
// trusts the tasks folder now or later, so a wispd slow to give its config
// is a miss at client.ProbeBudget, not at client.ReadBudget: install-hooks
// trusts later, without waiting.
func TestTrustEarlyGivesUpOnASlowConfigAtTheProbeBudget(t *testing.T) {
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case wire.PathHealth:
			_ = json.NewEncoder(w).Encode(wire.Health{OK: true})
		case wire.PathConfig:
			select {
			case <-r.Context().Done():
			case <-time.After(client.ReadBudget + time.Second):
			}
		}
	}))
	start := time.Now()
	line, later := trustEarly(context.Background(), client.Reach{Paths: p})
	took := time.Since(start)
	if line != "" || !later {
		t.Errorf("trustEarly = %q, %v; want nothing said and later", line, later)
	}
	if took >= client.ReadBudget/2 {
		t.Errorf("trustEarly took %v, want a miss at the probe budget (%v)", took, client.ProbeBudget)
	}
}
