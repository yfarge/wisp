package command

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"wisp/config"
)

func TestPurgeRunsAtBackgroundPriorityWhereItCan(t *testing.T) {
	found := func(string) (string, error) { return "/usr/sbin/taskpolicy", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	if got, want := purgeCommand("/u/bin/wisp", found), []string{"/usr/sbin/taskpolicy", "-b", "/u/bin/wisp", "_purge"}; !reflect.DeepEqual(got, want) {
		t.Errorf("with taskpolicy: %q, want %q", got, want)
	}
	if got, want := purgeCommand("/u/bin/wisp", missing), []string{"/u/bin/wisp", "_purge"}; !reflect.DeepEqual(got, want) {
		t.Errorf("without taskpolicy: %q, want %q", got, want)
	}
}

func TestPurgeLogLivesInTheStateFolder(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/s")
	if got := purgeLog(); got != "/s/wisp/logs/purge.log" {
		t.Errorf("purgeLog() = %s", got)
	}
}

func TestTrashDirsAreTheTasksTrashThenTheOldRoots(t *testing.T) {
	cfg := &config.Config{TasksDir: "/t"}
	if got := trashDirs(cfg); !reflect.DeepEqual(got, []string{"/t/.trash"}) {
		t.Errorf("without an old root: %q", got)
	}
	cfg.OldRoot = "/o"
	if got, want := trashDirs(cfg), []string{"/t/.trash", "/o/.trash"}; !reflect.DeepEqual(got, want) {
		t.Errorf("with an old root: %q, want %q", got, want)
	}
	if trashDir(cfg) != "/t/.trash" {
		t.Errorf("trashDir = %q", trashDir(cfg))
	}
}

func TestPurgeEmptiesTheOldTrashToo(t *testing.T) {
	base := t.TempDir()
	cfg := &config.Config{TasksDir: filepath.Join(base, "tasks"), OldRoot: filepath.Join(base, "old")}
	var entries []string
	for _, d := range trashDirs(cfg) {
		e := filepath.Join(d, "20260101-x")
		if err := os.MkdirAll(filepath.Join(e, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(e, "sub", "f"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, e)
	}
	if err := purgeAll(cfg, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if _, err := os.Stat(e); !os.IsNotExist(err) {
			t.Errorf("%s survived the purge (%v)", e, err)
		}
	}
}
