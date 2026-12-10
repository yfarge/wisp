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
	f.Queue("print", printOut, 0)
	f.Answer("print", "", 113)
	if err := launchd.Install(uid, launchd.Label, path, []byte("<plist/>")); err != nil {
		t.Fatal(err)
	}
	want := []launchd.Command{
		{"print", "gui/501/dev.wisp.daemon"},
		{"bootout", "gui/501/dev.wisp.daemon"},
		{"print", "gui/501/dev.wisp.daemon"},
		{"bootstrap", "gui/501", path},
	}
	if got := f.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

// launchd can still hold a booted-out agent while its process stops, and a
// bootstrap then fails. Install waits for print to say it's gone.
func TestInstallWaitsForTheBootedOutAgentToUnloadBeforeBootstrapping(t *testing.T) {
	path := plistIn(t)
	f := launchdtest.NewFake(t)
	f.Queue("print", printOut, 0)
	f.Queue("print", printOut, 0)
	f.Queue("print", printOut, 0)
	f.Answer("print", "", 113)
	if err := launchd.Install(uid, launchd.Label, path, []byte("<plist/>")); err != nil {
		t.Fatal(err)
	}
	if got, want := verbs(f.Calls()), []string{"print", "bootout", "print", "print", "print", "bootstrap"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestInstallTimesOutWhenTheBootedOutAgentStaysLoaded(t *testing.T) {
	launchd.ShortenWaits(t)
	path := plistIn(t)
	f := launchdtest.NewFake(t)
	f.Answer("print", printOut, 0)
	err := launchd.Install(uid, launchd.Label, path, []byte("<plist/>"))
	if err == nil || !strings.Contains(err.Error(), "gui/501/dev.wisp.daemon") || !strings.Contains(err.Error(), "still loaded") {
		t.Fatalf("err = %v, want one naming the agent that's still loaded", err)
	}
	for _, c := range f.Calls() {
		if c[0] == "bootstrap" {
			t.Fatalf("bootstrapped an agent launchd still holds: %v", f.Calls())
		}
	}
}

func TestInstallRetriesABootstrapThatFailsWithExit5(t *testing.T) {
	launchd.ShortenWaits(t)
	path := plistIn(t)
	f := launchdtest.NewFake(t)
	f.Answer("print", "", 113)
	f.Queue("bootstrap", "Bootstrap failed: 5: Input/output error\n", 5)
	if err := launchd.Install(uid, launchd.Label, path, []byte("<plist/>")); err != nil {
		t.Fatal(err)
	}
	if got, want := verbs(f.Calls()), []string{"print", "bootstrap", "bootstrap"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestInstallReportsAFailedBootstrapWithLaunchctlsOutput(t *testing.T) {
	launchd.ShortenWaits(t)
	path := plistIn(t)
	f := launchdtest.NewFake(t)
	f.Answer("print", "", 113)
	f.Answer("bootstrap", "Bootstrap failed: 5: Input/output error\n", 5)
	err := launchd.Install(uid, launchd.Label, path, []byte("<plist/>"))
	if err == nil || !strings.Contains(err.Error(), "Bootstrap failed: 5: Input/output error") {
		t.Fatalf("err = %v", err)
	}
	if got := len(f.Calls()) - 1; got != launchd.BootstrapTries() {
		t.Errorf("bootstrap ran %d times, want %d", got, launchd.BootstrapTries())
	}
}

func TestInstallDoesntRetryABootstrapThatFailsOtherwise(t *testing.T) {
	path := plistIn(t)
	f := launchdtest.NewFake(t)
	f.Answer("print", "", 113)
	f.Answer("bootstrap", "Bootstrap failed: 37: Operation already in progress\n", 37)
	if err := launchd.Install(uid, launchd.Label, path, []byte("<plist/>")); err == nil {
		t.Fatal("Install succeeded")
	}
	if got, want := verbs(f.Calls()), []string{"print", "bootstrap"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

// A failed install leaves no plist of its own, so the agent it couldn't load
// doesn't load at the next login either.
func TestAFailedInstallRemovesThePlistItWrote(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(*launchdtest.Fake)
	}{
		{"print", func(f *launchdtest.Fake) { f.Answer("print", "Bad request.\n", 1) }},
		{"bootout", func(f *launchdtest.Fake) {
			f.Answer("print", printOut, 0)
			f.Answer("bootout", "Boot-out failed: 1\n", 1)
		}},
		{"bootstrap", func(f *launchdtest.Fake) {
			f.Answer("print", "", 113)
			f.Answer("bootstrap", "Bootstrap failed: 1\n", 1)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := plistIn(t)
			tc.fail(launchdtest.NewFake(t))
			if err := launchd.Install(uid, launchd.Label, path, []byte("<plist/>")); err == nil {
				t.Fatal("Install succeeded")
			}
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Errorf("the plist is still there: %v", err)
			}
			if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".wisp-plist-*")); len(left) != 0 {
				t.Errorf("temp files left: %v", left)
			}
		})
	}
}

func TestAFailedInstallPutsThePreviousPlistBack(t *testing.T) {
	path := plistIn(t)
	f := launchdtest.NewFake(t)
	f.Answer("print", "", 113)
	f.Answer("bootstrap", "Bootstrap failed: 1\n", 1)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("<old/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := launchd.Install(uid, launchd.Label, path, []byte("<new/>")); err == nil {
		t.Fatal("Install succeeded")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "<old/>" {
		t.Errorf("plist = %q, %v; want the previous one", b, err)
	}
}

func TestInstallCommandsAreWhatInstallRuns(t *testing.T) {
	for _, loaded := range []bool{false, true} {
		path := plistIn(t)
		f := launchdtest.NewFake(t)
		if loaded {
			f.Queue("print", printOut, 0)
		}
		f.Answer("print", "", 113)
		if err := launchd.Install(uid, launchd.Label, path, []byte("<plist/>")); err != nil {
			t.Fatal(err)
		}
		var got []launchd.Command
		for _, c := range f.Calls() {
			if c[0] != "print" {
				got = append(got, c)
			}
		}
		if want := launchd.InstallCommands(uid, launchd.Label, path, loaded); !reflect.DeepEqual(got, want) {
			t.Fatalf("loaded=%v: calls other than print = %v, want %v", loaded, got, want)
		}
	}
}

func verbs(calls []launchd.Command) []string {
	var out []string
	for _, c := range calls {
		out = append(out, c[0])
	}
	return out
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
	if got, want := f.Calls(), []launchd.Command{{"print", "gui/501/dev.wisp.daemon"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}
