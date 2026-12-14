package remove

import (
	"context"
	"errors"
	"testing"

	"wisp/lib/domain-platform-policy/check"
)

// Each of the remove's steps checks the policy first, so with no caller
// it does nothing and says so.
func TestEveryRemoveStepChecksThePolicy(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend")
	s := Deps{Store: r.st, Exe: "/bin/wisp"}.steps()
	ctx := context.Background()
	for name, step := range map[string]func() error{
		"CaptureSnapshot": func() error { return s.CaptureSnapshot(ctx, x.id) },
		"ResumeSession":   func() error { return s.ResumeSession(ctx, x.id) },
		"OpenRepoWindows": func() error { return s.OpenRepoWindows(ctx, x.id, "backend") },
		"Purge":           func() error { return s.Purge(ctx) },
	} {
		if err := step(); !errors.Is(err, check.ErrNoCaller) {
			t.Errorf("%s with no caller = %v, want ErrNoCaller", name, err)
		}
	}
}
