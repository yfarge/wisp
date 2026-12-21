package cli

import (
	"context"
	"errors"
	"testing"

	"wisp/lib/client"
	"wisp/lib/common/errs"
)

// A wait whose wisp was replaced since it started (an upgrade) runs the
// new build in its place, rather than wait on a wispd it can't talk to.
func TestSetupWaitRunsTheNewBuildOnceReplaced(t *testing.T) {
	realReconnect, realExec := reconnect, execSelf
	t.Cleanup(func() { reconnect, execSelf = realReconnect, realExec })
	reconnect = func(context.Context) (*client.Client, error) {
		return nil, errs.New(errs.Internal, "%w", &client.StaleError{Skew: &client.SkewError{}, Replaced: true})
	}
	ran := errors.New("ran the new build")
	execSelf = func() error { return ran }
	if err := waitForSetup("feat/backend", false); !errors.Is(err, ran) {
		t.Errorf("waitForSetup once replaced = %v, want the new build run", err)
	}
}
