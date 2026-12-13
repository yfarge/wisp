package launchdtest_test

import (
	"fmt"
	"os/exec"
	"reflect"
	"testing"

	"wisp/lib/gateway/launchd"
	"wisp/lib/gateway/launchd/launchdtest"
)

// A call is recorded whole: one that is listed already holds all its
// arguments, so a test that waits for a call started without waiting
// never reads it half written.
func TestACallIsRecordedWhole(t *testing.T) {
	f := launchdtest.NewFake(t)
	want := launchd.Command{"kickstart"}
	for i := 0; i < 20000; i++ {
		want = append(want, fmt.Sprintf("arg-%d", i))
	}
	cmd := exec.Command("launchctl", want...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Wait() }()
	for {
		calls := f.Calls()
		if len(calls) == 0 {
			continue
		}
		if !reflect.DeepEqual(calls[0], want) {
			t.Fatalf("the first call read holds %d arguments, want %d", len(calls[0]), len(want))
		}
		return
	}
}
