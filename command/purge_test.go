package command

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"wisp/lib/common/errs"
	taskconfig "wisp/lib/domain-task/config"
	worktreeconfig "wisp/lib/domain-worktree/config"
)

func TestPurgeLogLivesInTheStateFolder(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/s")
	if got := purgeLog(); got != "/s/wisp/logs/purge.log" {
		t.Errorf("purgeLog() = %s", got)
	}
}

func TestTrashDirsAreTheTasksTrashThenTheOldRoots(t *testing.T) {
	tasks := taskconfig.Section{TasksDir: "/t"}
	var worktrees worktreeconfig.Section
	if got := trashDirs(tasks, worktrees); !reflect.DeepEqual(got, []string{"/t/.trash"}) {
		t.Errorf("without an old root: %q", got)
	}
	worktrees.OldRoot = "/o"
	if got, want := trashDirs(tasks, worktrees), []string{"/t/.trash", "/o/.trash"}; !reflect.DeepEqual(got, want) {
		t.Errorf("with an old root: %q, want %q", got, want)
	}
	if trashDir(tasks, worktrees) != "/t/.trash" {
		t.Errorf("trashDir = %q", trashDir(tasks, worktrees))
	}
}

func TestPurgeEmptiesTheOldTrashToo(t *testing.T) {
	base := t.TempDir()
	tasks := taskconfig.Section{TasksDir: filepath.Join(base, "tasks")}
	worktrees := worktreeconfig.Section{OldRoot: filepath.Join(base, "old")}
	var entries []string
	for _, d := range trashDirs(tasks, worktrees) {
		e := filepath.Join(d, "20260101-x")
		if err := os.MkdirAll(filepath.Join(e, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(e, "sub", "f"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, e)
	}
	if err := purgeAll(trashDirs(tasks, worktrees), io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if _, err := os.Stat(e); !os.IsNotExist(err) {
			t.Errorf("%s survived the purge (%v)", e, err)
		}
	}
}

// A purge that fails says why in its log, so _purge fails with nothing
// more to say. HOME has no config.toml, and the log goes in a state
// folder of the test's own.
func TestPurgeThatFailsIsQuiet(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	old := purgeAll
	purgeAll = func([]string, io.Writer) error { return errors.New("can't delete") }
	t.Cleanup(func() { purgeAll = old })
	err := RunPurge(nil)
	e, ok := err.(*errs.Error)
	if !ok || !e.Quiet || e.Code != errs.Internal {
		t.Errorf("error %v (%T), want a quiet internal error", err, err)
	}
}
