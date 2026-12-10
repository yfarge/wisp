package launchd_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"wisp/lib/gateway/launchd"
	"wisp/lib/gateway/launchd/launchdtest"
)

const uid = 501

func plistIn(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return launchd.PlistPath(home)
}

func TestInstallWritesThePlistAndBootstrapsIt(t *testing.T) {
	path := plistIn(t)
	f := launchdtest.NewFake(t)
	f.Answer("print", "", 113)
	if err := launchd.Install(uid, launchd.Label, path, []byte("<plist/>")); err != nil {
		t.Fatal(err)
	}
	want := []launchd.Command{
		{"print", "gui/501/dev.wisp.daemon"},
		{"bootstrap", "gui/501", path},
	}
	if got := f.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v", st.Mode().Perm())
	}
	if b, _ := os.ReadFile(path); string(b) != "<plist/>" {
		t.Fatalf("content = %q", b)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".wisp-plist-*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestInstallBootsOutALoadedAgentFirst(t *testing.T) {
	path := plistIn(t)
	f := launchdtest.NewFake(t)
	f.Answer("print", printOut, 0)
	if err := launchd.Install(uid, launchd.Label, path, []byte("<plist/>")); err != nil {
		t.Fatal(err)
	}
	want := []launchd.Command{
		{"print", "gui/501/dev.wisp.daemon"},
		{"bootout", "gui/501/dev.wisp.daemon"},
		{"bootstrap", "gui/501", path},
	}
	if got := f.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestInstallReportsAFailedBootstrapWithLaunchctlsOutput(t *testing.T) {
	path := plistIn(t)
	f := launchdtest.NewFake(t)
	f.Answer("print", "", 113)
	f.Answer("bootstrap", "Bootstrap failed: 5: Input/output error\n", 5)
	err := launchd.Install(uid, launchd.Label, path, []byte("<plist/>"))
	if err == nil || !strings.Contains(err.Error(), "Bootstrap failed: 5: Input/output error") {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallCommandsAreWhatInstallRuns(t *testing.T) {
	for _, loaded := range []bool{false, true} {
		path := plistIn(t)
		f := launchdtest.NewFake(t)
		if loaded {
			f.Answer("print", printOut, 0)
		} else {
			f.Answer("print", "", 113)
		}
		if err := launchd.Install(uid, launchd.Label, path, []byte("<plist/>")); err != nil {
			t.Fatal(err)
		}
		want := launchd.InstallCommands(uid, launchd.Label, path, loaded)
		if got := f.Calls()[1:]; !reflect.DeepEqual(got, want) {
			t.Fatalf("loaded=%v: calls after print = %v, want %v", loaded, got, want)
		}
	}
}

func TestUninstallBootsOutAndRemovesThePlist(t *testing.T) {
	path := plistIn(t)
	f := launchdtest.NewFake(t)
	f.Answer("print", printOut, 0)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := launchd.Uninstall(uid, launchd.Label, path); err != nil {
		t.Fatal(err)
	}
	want := []launchd.Command{
		{"print", "gui/501/dev.wisp.daemon"},
		{"bootout", "gui/501/dev.wisp.daemon"},
	}
	if got := f.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("plist still there: %v", err)
	}
}

func TestUninstallWithNothingLoadedRemovesOnlyThePlist(t *testing.T) {
	path := plistIn(t)
	f := launchdtest.NewFake(t)
	f.Answer("print", "", 113)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := launchd.Uninstall(uid, launchd.Label, path); err != nil {
		t.Fatal(err)
	}
	if got := f.Calls(); len(got) != 1 || got[0][0] != "print" {
		t.Fatalf("calls = %v", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("plist still there: %v", err)
	}
}

func TestUninstallWithNothingInstalledIsFine(t *testing.T) {
	path := plistIn(t)
	f := launchdtest.NewFake(t)
	f.Answer("print", "", 113)
	if err := launchd.Uninstall(uid, launchd.Label, path); err != nil {
		t.Fatal(err)
	}
}
