package cli

import (
	"context"
	"errors"
	"strings"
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

// A setup window's prompt takes only the keys it offers: r on a prompt
// that offers only q is ignored, and ctrl-c, ctrl-d or the end of input
// are q.
func TestAPromptTakesOnlyTheKeysItOffers(t *testing.T) {
	for _, c := range []struct {
		p     prompt
		input string
		want  byte
	}{
		{closeOnly, "rq", 'q'},
		{closeOnly, "rR", 'q'},
		{retryOrClose, "xR", 'r'},
		{retryOrClose, "\x03", 'q'},
		{retryOrClose, "\x04", 'q'},
	} {
		if got := readKey(strings.NewReader(c.input), c.p); got != c.want {
			t.Errorf("readKey(%q) on %q = %q, want %q", c.input, c.p.shows, got, c.want)
		}
	}
}
