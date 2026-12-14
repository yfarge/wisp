package command

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	claudeh "wisp/lib/domain-agent/harness/claude"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// isolatedState gives a test that runs a command in this process a HOME
// and a state folder of its own, with a wispd there (testDaemon) that made
// the store. HOME holds .config/wisp/config.toml, whose tasks_dir is
// $HOME/tasks, followed by any toml given. Claude Code's config is under
// that HOME too, never CLAUDE_CONFIG_DIR. Like stateDir, it clears
// WISP_STATE_DIR and TMUX_PANE. It returns HOME.
func isolatedState(t *testing.T, toml ...string) string {
	t.Helper()
	return isolatedWispd(t, toml...).home
}

// isolated is isolatedWispd's wispd and HOME.
type isolated struct {
	testWispd
	home string
}

// isolatedWispd is isolatedState, giving its wispd, with the HOME it
// reads.
func isolatedWispd(t *testing.T, toml ...string) (w isolated) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := filepath.Join(home, ".config", "wisp")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf("tasks_dir = %q\n", filepath.Join(home, "tasks")) + strings.Join(toml, "\n")
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	w.testWispd, w.home = testDaemonIn(t, home), home
	t.Setenv("WISP_STATE_DIR", "")
	t.Setenv("TMUX_PANE", "") // no tmux lookups for the actor
	return w
}

// usageErr checks that err is a usage text, printed as it is: code usage,
// Plain, and the text want.
func usageErr(t *testing.T, err error, want string) {
	t.Helper()
	e, ok := err.(*errs.Error)
	switch {
	case !ok:
		t.Errorf("error %v (%T), want the usage text %q", err, err, want)
	case e.Code != errs.Usage || !e.Plain:
		t.Errorf("error %q has code %q, Plain %v; want usage, Plain", e, e.Code, e.Plain)
	case e.Error() != want:
		t.Errorf("usage text %q, want %q", e, want)
	}
}

// codeErr checks that err has the code code and the text want, and is
// printed after "wisp: " (not Plain).
func codeErr(t *testing.T, err error, code errs.Code, want string) {
	t.Helper()
	if err == nil {
		t.Errorf("no error, want %s %q", code, want)
		return
	}
	if got := errs.CodeOf(err); got != code {
		t.Errorf("error %q has code %q, want %q", err, got, code)
	}
	if e, ok := err.(*errs.Error); ok && e.Plain {
		t.Errorf("error %q is Plain, want it printed after wisp: ", err)
	}
	if err.Error() != want {
		t.Errorf("error %q, want %q", err, want)
	}
}

// stdoutOf is what f prints on stdout, as stderrOf is for stderr.
func stdoutOf(t *testing.T, f func()) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	old := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = old }()
	f()
	data, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestReadCommandsRejectArgumentsWithAUsageError(t *testing.T) {
	isolatedState(t)
	usageErr(t, RunList([]string{"x"}), "usage: wisp list [--all] [--json]")
	usageErr(t, RunInfo([]string{"a", "b"}), "usage: wisp info [<task>[/<repo>]]")
	usageErr(t, RunExplain(nil), "usage: wisp explain <task | %N | pane id>")
	usageErr(t, RunCompletion([]string{"fish"}), "usage: wisp completion <zsh|bash>")
}

func TestInfoOfAnUnknownTaskIsNotFound(t *testing.T) {
	isolatedState(t)
	codeErr(t, RunInfo([]string{"nosuch"}), errs.NotFound, "no task called nosuch")
}

func TestWatchAgentWithBadArgumentsIsQuiet(t *testing.T) {
	isolatedState(t)
	err := RunWatchAgent([]string{"only", "two"})
	e, ok := err.(*errs.Error)
	if !ok || e.Code != errs.Usage || !e.Quiet {
		t.Errorf("error %v (%T), want a quiet usage error", err, err)
	}
}

func TestSmallWritersRejectArgumentsWithAUsageError(t *testing.T) {
	isolatedState(t)
	usageErr(t, RunAbout(nil), `usage: wisp about [<task>] "<outcome>" | wisp about [<task>] --clear`)
	usageErr(t, RunDone(nil), `usage: wisp done [<task>] "<reason>" | wisp done [<task>] --clear`)
	usageErr(t, RunTitle(nil), `usage: wisp title "<name>"`)
	usageErr(t, RunArchive([]string{"a", "b"}), "usage: wisp archive [<task>]")
	usageErr(t, RunDB(nil), "usage: wisp db restore [backup]")
	usageErr(t, RunImport([]string{"--bogus"}), "usage: wisp import [--dry-run]")
	usageErr(t, RunPrune([]string{"x"}), "usage: wisp prune [--yes] [--older-than <days, or 8w>]")
	usageErr(t, RunInstallHooks([]string{"--bogus"}), "usage: wisp install-hooks [--remove]")
}

func TestTitleAsTheUserOutsideAPaneIsNotFound(t *testing.T) {
	isolatedState(t)
	t.Setenv("AI_AGENT", "")
	codeErr(t, RunTitle([]string{"x"}), errs.NotFound, "wisp title names the conversation of an agent in a wisp task's pane; this isn't one")
}

func TestAgentTitleOutsideAPaneIsNotFound(t *testing.T) {
	isolatedState(t)
	actAsAgent(t)
	codeErr(t, RunTitle([]string{"x"}), errs.NotFound, "wisp title names the conversation of an agent in a wisp task's pane; this isn't one")
}

func TestInstallHooksSaysNothingMoreWhenItFails(t *testing.T) {
	home := isolatedState(t)
	t.Setenv("AI_AGENT", "")
	tmp := filepath.Join(home, ".claude", "settings.json.wisp-tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	// Every path install-hooks writes must be under the test's HOME.
	for _, f := range []func() (string, error){claudeSettingsPath, claudeConfigDir, claudeh.StatePath} {
		p, err := f()
		if err != nil || !strings.HasPrefix(p, home) {
			t.Fatalf("path %q (%v) is not under HOME %q", p, err, home)
		}
	}
	var err error
	out := stdoutOf(t, func() { err = RunInstallHooks(nil) })
	if err == nil || !strings.Contains(err.Error(), tmp) {
		t.Errorf("error %v, want one naming %s", err, tmp)
	}
	if strings.Contains(out, "now trusts") || strings.Contains(out, "the skill") {
		t.Errorf("stdout %q, want no trust or skill line", out)
	}
	// The skill was installed and the folder trusted; only the lines were held back.
	if _, err := os.Stat(skillPath(filepath.Join(home, ".claude"))); err != nil {
		t.Errorf("the skill wasn't installed: %v", err)
	}
	state, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil || !strings.Contains(string(state), filepath.Join(home, "tasks")) {
		t.Errorf("%s (%v), want it to trust %s", state, err, filepath.Join(home, "tasks"))
	}
}

func TestDoneOutsideATaskIsNotFound(t *testing.T) {
	isolatedState(t)
	t.Setenv("AI_AGENT", "")
	t.Chdir(t.TempDir())
	codeErr(t, RunDone([]string{"x"}), errs.NotFound, "you're not in a task; name one")
}

func TestAddRejectsArgumentsWithAUsageError(t *testing.T) {
	isolatedState(t)
	t.Chdir(t.TempDir())
	usageErr(t, RunAdd(nil), `usage: wisp add <task> [base-ref] [--repos a,b] [--about "<outcome>"] [--brief <file>] [--no-attach]`)
}

func TestAddOutsideARepoWithoutReposIsUsage(t *testing.T) {
	isolatedState(t)
	dir := t.TempDir()
	// git must never look above dir, so a repo around the temp folder can't be found.
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	t.Chdir(dir)
	codeErr(t, RunAdd([]string{"X"}), errs.Usage, "wisp add must be run from within a git repository, or name repos with --repos")
}

func TestAddingToAFolderThatIsntATaskIsAConflict(t *testing.T) {
	home := isolatedState(t)
	t.Setenv("AI_AGENT", "")
	t.Chdir(t.TempDir())
	folder := filepath.Join(home, "tasks", "Z")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	codeErr(t, RunAdd([]string{"Z", "--repos", "backend", "--no-attach"}), errs.Conflict, folder+" exists and isn't a task's folder")

	st, err := sqlite.Open(sqlite.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, table := range []string{"task", "worktree"} {
		var n int
		if err := st.DB.QueryRow(`SELECT count(*) FROM ` + table + ` WHERE name = 'Z'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%d %s rows for Z, want none", n, table)
		}
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the refused add left %d entries in %s, want none", len(entries), folder)
	}
}

func TestResumeRejectsArgumentsWithAUsageError(t *testing.T) {
	isolatedState(t)
	const want = "usage: wisp resume <task> [--no-attach]\n       wisp resume --all [--no-attach]"
	usageErr(t, RunResume(nil), want)
	usageErr(t, RunResume([]string{"a", "--all"}), want)
}

func TestResumeOfAGoneWorktreeIsNotFound(t *testing.T) {
	home := isolatedState(t)
	t.Setenv("AI_AGENT", "")
	// Recorded, but its folder was never made: as if it were deleted.
	recordTask(t, home, "A")
	codeErr(t, RunResume([]string{"A", "--no-attach"}), errs.NotFound, "the worktree of backend/A no longer exists")
}

func TestRenameRejectsArgumentsWithAUsageError(t *testing.T) {
	isolatedState(t)
	const want = "usage: wisp rename <old> <new> [--branch]"
	usageErr(t, RunRename([]string{"x"}), want)
	usageErr(t, RunRename([]string{"a", "b", "c"}), want)
	codeErr(t, RunRename([]string{"x", "bad.name"}), errs.Usage, "invalid name 'bad.name': must contain only alphanumeric characters, hyphens, and underscores")
}

// recordTask records a task named name with one worktree of backend whose
// folder is never made.
func recordTask(t *testing.T, home, name string) {
	t.Helper()
	recordTaskOf(t, home, name, "backend")
}

// recordTaskOf records a task named name with a worktree of each repo,
// whose folders are never made, and returns the task's folder.
func recordTaskOf(t *testing.T, home, name string, repos ...string) string {
	t.Helper()
	st, err := sqlite.Open(sqlite.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	folder := filepath.Join(home, "tasks", name)
	for _, r := range repos {
		w := &task.Worktree{Name: name, Repo: "github.com/acme/" + r, RepoName: r, Path: filepath.Join(folder, r)}
		if err := recordAdd(st, w, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
			t.Fatal(err)
		}
	}
	return folder
}

func TestRenameCollisionsListEveryOne(t *testing.T) {
	home := isolatedState(t)
	t.Setenv("AI_AGENT", "")
	recordTask(t, home, "A")
	recordTask(t, home, "B")
	if err := os.MkdirAll(filepath.Join(home, "tasks", "B"), 0o755); err != nil {
		t.Fatal(err)
	}
	codeErr(t, RunRename([]string{"A", "B"}), errs.Conflict, "can't rename A to B:\n  backend/B already exists\n  a session called B already exists\n  "+
		filepath.Join(home, "tasks", "B")+" already exists")
	// The refused rename changed nothing.
	st, err := sqlite.Open(sqlite.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := task.FindTask(st, "A"); err != nil {
		t.Errorf("task A is gone after a refused rename: %v", err)
	}
	if _, err := task.FindTask(st, "B"); err != nil {
		t.Errorf("task B is gone after a refused rename: %v", err)
	}
}

func TestRenameToTheSameNameIsAConflict(t *testing.T) {
	home := isolatedState(t)
	t.Setenv("AI_AGENT", "")
	recordTask(t, home, "A")
	codeErr(t, RunRename([]string{"A", "A"}), errs.Conflict, "A is already called A")
}

func TestRenameOfAWorktreeIsUsage(t *testing.T) {
	home := isolatedState(t)
	t.Setenv("AI_AGENT", "")
	recordTask(t, home, "A")
	codeErr(t, RunRename([]string{"A/backend", "C"}), errs.Usage, "a task is renamed whole; wisp rename A <new> renames it")
}

func TestSetupRejectsArgumentsWithAUsageError(t *testing.T) {
	isolatedState(t)
	const want = "usage: wisp setup [<task>[/<repo>]]"
	usageErr(t, RunSetup([]string{"--bogus"}), want)
	usageErr(t, RunSetup([]string{"--run", "x", "y"}), want)
}

// The setup window's process names its run by qid; a person may name it by
// its display id. Either names the run, which must be the worktree's.
func TestSetupRunNamesItsRunByQidOrDisplayID(t *testing.T) {
	home := isolatedState(t)
	t.Setenv("AI_AGENT", "")
	recordTaskOf(t, home, "P", "backend", "frontend")
	st, err := sqlite.Open(sqlite.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	w, err := lookupWorktree(st, cfg.Task, "P/backend")
	if err != nil {
		t.Fatal(err)
	}
	id, err := setupruns.Begin(st, setupTarget(w))
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	want := "setup run " + id.DisplayID() + " isn't P/frontend's"
	for _, ref := range []string{string(id), id.DisplayID()} {
		codeErr(t, RunSetup([]string{"--run", ref, "P/frontend"}), errs.Usage, want)
	}
}

func TestSetupWaitForATaskOfTwoIsUsage(t *testing.T) {
	home := isolatedState(t)
	t.Setenv("AI_AGENT", "")
	recordTaskOf(t, home, "P", "backend", "frontend")
	codeErr(t, RunSetup([]string{"--wait", "P"}), errs.Usage, "P has more than one worktree; name one, as P/backend")
}

// With no session, wisp setup runs each worktree's setup here. It goes on
// past the first that fails, says why each failed, and then fails with
// nothing more to say.
func TestSetupRerunOfTwoFailuresSaysBothThenFailsQuietly(t *testing.T) {
	home := isolatedState(t, `setup = ["false"]`)
	t.Setenv("AI_AGENT", "")
	folder := recordTaskOf(t, home, "P", "backend", "frontend")
	for _, r := range []string{"backend", "frontend"} {
		if err := os.MkdirAll(filepath.Join(folder, r), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	stderr := stderrOf(t, func() { stdoutOf(t, func() { err = RunSetup([]string{"P"}) }) })
	for _, r := range []string{"backend", "frontend"} {
		if !strings.Contains(stderr, "wisp: setup failed for P/"+r+" (exit 1); log: ") {
			t.Errorf("stderr %q, want a line saying P/%s's setup failed", stderr, r)
		}
	}
	if n := strings.Count(stderr, "wisp: "); n != 2 {
		t.Errorf("stderr %q has %d wisp: lines, want 2", stderr, n)
	}
	e, ok := err.(*errs.Error)
	if !ok || !e.Quiet || e.Code != errs.Internal {
		t.Errorf("error %v (%T), want a quiet internal error", err, err)
	}
}

func TestRemoveRejectsArgumentsWithAUsageError(t *testing.T) {
	isolatedState(t)
	const want = "usage: wisp remove <task>[/<repo>] [--force | --allow-unpushed] [--delete-branch]"
	usageErr(t, RunRemove(nil), want)
	usageErr(t, RunRemove([]string{"a", "b", "--force"}), want)
}

func TestMigrateRejectsArgumentsWithAUsageError(t *testing.T) {
	isolatedState(t)
	const want = "usage: wisp migrate [--yes] [--name <old>=<new>]…"
	usageErr(t, RunMigrate([]string{"--bogus"}), want)
	usageErr(t, RunMigrate([]string{"--yes", "--name"}), want)
}

// Outside tmux the picker has nowhere to run. TMUX, WISP_TMUX_SOCKET and
// tmux itself are gone, so a picker that went on couldn't reach the
// developer's tmux server.
func TestPickOutsideTmuxIsUsage(t *testing.T) {
	isolatedState(t)
	t.Setenv("AI_AGENT", "")
	t.Setenv("TMUX", "")
	t.Setenv("WISP_TMUX_SOCKET", "")
	t.Setenv("PATH", t.TempDir())
	codeErr(t, RunPick(nil), errs.Usage, "wisp pick runs inside tmux (prefix + s once wisp tmux-init is in tmux.conf)")
}

// A purge that fails says why in its log, so _purge fails with nothing
// more to say.
func TestPurgeThatFailsIsQuiet(t *testing.T) {
	isolatedState(t)
	old := purgeAll
	purgeAll = func([]string, io.Writer) error { return errors.New("can't delete") }
	t.Cleanup(func() { purgeAll = old })
	err := RunPurge(nil)
	e, ok := err.(*errs.Error)
	if !ok || !e.Quiet || e.Code != errs.Internal {
		t.Errorf("error %v (%T), want a quiet internal error", err, err)
	}
}
