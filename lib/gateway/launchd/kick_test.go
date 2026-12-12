package launchd_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/lib/gateway/launchd"
	"wisp/lib/gateway/launchd/launchdtest"
)

func TestKickstartRunsLaunchctlKickstart(t *testing.T) {
	f := launchdtest.NewFake(t)
	if err := launchd.Kickstart(uid, launchd.Label); err != nil {
		t.Fatal(err)
	}
	if got, want := f.Calls(), []launchd.Command{{"kickstart", "gui/501/dev.wisp.daemon"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	if f.Kicked() != 1 {
		t.Errorf("Kicked = %d, want 1", f.Kicked())
	}
}

func TestKickstartOfAnUnloadedAgentIsErrNotInstalled(t *testing.T) {
	f := launchdtest.NewFake(t)
	f.Answer("kickstart", "Could not find service \"dev.wisp.daemon\" in domain for user gui: 501\n", 113)
	if err := launchd.Kickstart(uid, launchd.Label); !errors.Is(err, launchd.ErrNotInstalled) {
		t.Fatalf("err = %v, want ErrNotInstalled", err)
	}
}

func TestKickstartReportsOtherFailuresWithLaunchctlsOutput(t *testing.T) {
	f := launchdtest.NewFake(t)
	f.Answer("kickstart", "boom\n", 1)
	err := launchd.Kickstart(uid, launchd.Label)
	if err == nil || errors.Is(err, launchd.ErrNotInstalled) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, want one carrying launchctl's output", err)
	}
}

func TestRestartRunsKickstartK(t *testing.T) {
	f := launchdtest.NewFake(t)
	if err := launchd.Restart(uid, launchd.Label); err != nil {
		t.Fatal(err)
	}
	if got, want := f.Calls(), []launchd.Command{{"kickstart", "-k", "gui/501/dev.wisp.daemon"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	f.Answer("kickstart", "", 113)
	if err := launchd.Restart(uid, launchd.Label); !errors.Is(err, launchd.ErrNotInstalled) {
		t.Fatalf("err = %v, want ErrNotInstalled", err)
	}
}

// The fake's kickstart is held until the test lets it go, so a KickDetached
// that waited for launchctl would never return.
func TestKickDetachedDoesntWait(t *testing.T) {
	f := launchdtest.NewFake(t)
	release := f.Hold("kickstart")
	done := make(chan error, 1)
	go func() { done <- launchd.KickDetached(uid, launchd.Label) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		release()
		t.Fatal("KickDetached waited for the held launchctl")
	}
	f.WaitCalls(1)
	if got, want := f.Calls(), []launchd.Command{{"kickstart", "gui/501/dev.wisp.daemon"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	release()
}

func TestKickWithoutLaunchctlIsErrNoLaunchctl(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for name, kick := range map[string]func(int, string) error{
		"Kickstart":    launchd.Kickstart,
		"Restart":      launchd.Restart,
		"KickDetached": launchd.KickDetached,
	} {
		if err := kick(uid, launchd.Label); !errors.Is(err, launchd.ErrNoLaunchctl) {
			t.Errorf("%s: err = %v, want ErrNoLaunchctl", name, err)
		}
	}
}
