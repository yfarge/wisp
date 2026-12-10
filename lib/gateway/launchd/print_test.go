package launchd_test

import (
	"testing"

	"wisp/lib/gateway/launchd"
	"wisp/lib/gateway/launchd/launchdtest"
)

const printOut = `gui/501/dev.wisp.daemon = {
	active count = 1
	path = /Users/me/Library/LaunchAgents/dev.wisp.daemon.plist
	state = running

	program = /Users/me/.local/bin/wisp
	arguments = {
		/Users/me/.local/bin/wisp
		_daemon
	}
	last exit code = 75
	pid = 4242
	event triggers = {
		state = waiting
	}
}
`

func TestStatusReadsLaunchctlPrint(t *testing.T) {
	f := launchdtest.NewFake(t)
	f.Answer("print", printOut, 0)
	got, err := launchd.Status(501, launchd.Label)
	if err != nil {
		t.Fatal(err)
	}
	want := launchd.State{Loaded: true, Running: true, PID: 4242, Program: "/Users/me/.local/bin/wisp", LastExit: "75"}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	calls := f.Calls()
	if len(calls) != 1 || calls[0][0] != "print" || calls[0][1] != "gui/501/dev.wisp.daemon" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestStatusOfAnUnloadedAgent(t *testing.T) {
	f := launchdtest.NewFake(t)
	f.Answer("print", "Could not find service", 113)
	got, err := launchd.Status(501, launchd.Label)
	if err != nil {
		t.Fatal(err)
	}
	if got != (launchd.State{}) {
		t.Fatalf("got %+v", got)
	}
}

func TestStatusReportsOtherFailures(t *testing.T) {
	f := launchdtest.NewFake(t)
	f.Answer("print", "boom", 1)
	if _, err := launchd.Status(501, launchd.Label); err == nil {
		t.Fatal("want an error")
	}
}

func TestNoLaunchctlIsAnError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := launchd.Status(501, launchd.Label); err != launchd.ErrNoLaunchctl {
		t.Fatalf("Status: %v", err)
	}
	if err := launchd.Install(501, launchd.Label, t.TempDir()+"/x.plist", []byte("x")); err != launchd.ErrNoLaunchctl {
		t.Fatalf("Install: %v", err)
	}
	if err := launchd.Uninstall(501, launchd.Label, t.TempDir()+"/x.plist"); err != launchd.ErrNoLaunchctl {
		t.Fatalf("Uninstall: %v", err)
	}
}
