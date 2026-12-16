package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/errs"
	"wisp/lib/gateway/claude"
	"wisp/lib/testkit"
)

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
	testkit.IsolatedState(t)
	usageErr(t, RunList([]string{"x"}), "usage: wisp list [--all] [--json]")
	usageErr(t, RunInfo([]string{"a", "b"}), "usage: wisp info [<task>[/<repo>]]")
	usageErr(t, RunExplain(nil), "usage: wisp explain <task | %N | pane id>")
	usageErr(t, RunCompletion([]string{"fish"}), "usage: wisp completion <zsh|bash>")
}

func TestInfoOfAnUnknownTaskIsNotFound(t *testing.T) {
	testkit.IsolatedState(t)
	codeErr(t, RunInfo([]string{"nosuch"}), errs.NotFound, "no task called nosuch")
}

func TestSmallWritersRejectArgumentsWithAUsageError(t *testing.T) {
	testkit.IsolatedState(t)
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
	testkit.IsolatedState(t)
	t.Setenv("AI_AGENT", "")
	codeErr(t, RunTitle([]string{"x"}), errs.NotFound, "wisp title names the conversation of an agent in a wisp task's pane; this isn't one")
}

func TestAgentTitleOutsideAPaneIsNotFound(t *testing.T) {
	testkit.IsolatedState(t)
	actAsAgent(t)
	codeErr(t, RunTitle([]string{"x"}), errs.NotFound, "wisp title names the conversation of an agent in a wisp task's pane; this isn't one")
}

func TestInstallHooksSaysNothingMoreWhenItFails(t *testing.T) {
	home := testkit.IsolatedState(t).Home
	t.Setenv("AI_AGENT", "")
	tmp := filepath.Join(home, ".claude", "settings.json.wisp-tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	// Every path install-hooks writes must be under the test's HOME.
	for _, f := range []func() (string, error){claudeSettingsPath, claudeConfigDir, claude.StatePath} {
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
	testkit.IsolatedState(t)
	t.Setenv("AI_AGENT", "")
	t.Chdir(t.TempDir())
	codeErr(t, RunDone([]string{"x"}), errs.NotFound, "you're not in a task; name one")
}

func TestAddRejectsArgumentsWithAUsageError(t *testing.T) {
	testkit.IsolatedState(t)
	t.Chdir(t.TempDir())
	usageErr(t, RunAdd(nil), `usage: wisp add <task> [base-ref] [--repos a,b] [--about "<outcome>"] [--brief <file>] [--no-attach]`)
}

func TestAddOutsideARepoWithoutReposIsUsage(t *testing.T) {
	testkit.IsolatedState(t)
	dir := t.TempDir()
	// git must never look above dir, so a repo around the temp folder can't be found.
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	t.Chdir(dir)
	codeErr(t, RunAdd([]string{"X"}), errs.Usage, "wisp add must be run from within a git repository, or name repos with --repos")
}

func TestResumeRejectsArgumentsWithAUsageError(t *testing.T) {
	testkit.IsolatedState(t)
	const want = "usage: wisp resume <task> [--no-attach]\n       wisp resume --all [--no-attach]"
	usageErr(t, RunResume(nil), want)
	usageErr(t, RunResume([]string{"a", "--all"}), want)
}

func TestRenameRejectsArgumentsWithAUsageError(t *testing.T) {
	testkit.IsolatedState(t)
	const want = "usage: wisp rename <old> <new> [--branch]"
	usageErr(t, RunRename([]string{"x"}), want)
	usageErr(t, RunRename([]string{"a", "b", "c"}), want)
	codeErr(t, RunRename([]string{"x", "bad.name"}), errs.Usage, "invalid name 'bad.name': must contain only alphanumeric characters, hyphens, and underscores")
}

func TestSetupRejectsArgumentsWithAUsageError(t *testing.T) {
	testkit.IsolatedState(t)
	const want = "usage: wisp setup [<task>[/<repo>]]"
	usageErr(t, RunSetup([]string{"--bogus"}), want)
	usageErr(t, RunSetup([]string{"--run", "x", "y"}), want) // the setup window's process is wisp _setup now
	for _, args := range [][]string{nil, {"x", "y"}, {"abcdefgh"}, {"abcdefgh", "P/backend", "z"}} {
		usageErr(t, RunInternalSetup(args), "usage: wisp _setup <setup run> <task>/<repo>")
	}
}

func TestRemoveRejectsArgumentsWithAUsageError(t *testing.T) {
	testkit.IsolatedState(t)
	const want = "usage: wisp remove <task>[/<repo>] [--force | --allow-unpushed] [--delete-branch]"
	usageErr(t, RunRemove(nil), want)
	usageErr(t, RunRemove([]string{"a", "b", "--force"}), want)
}

func TestMigrateRejectsArgumentsWithAUsageError(t *testing.T) {
	testkit.IsolatedState(t)
	const want = "usage: wisp migrate [--yes] [--name <old>=<new>]…"
	usageErr(t, RunMigrate([]string{"--bogus"}), want)
	usageErr(t, RunMigrate([]string{"--yes", "--name"}), want)
}

// outputOf runs f with stdout and stderr going to one file, and gives
// what both wrote, in the order they wrote it.
func outputOf(t *testing.T, f func()) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = file, file
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
	f()
	data, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
