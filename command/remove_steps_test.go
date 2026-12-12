package command

import (
	"context"
	"errors"
	"testing"
	"time"

	"wisp/lib/common/qid"
	policycheck "wisp/lib/domain-platform-policy/check"
)

// Each step remove's run calls back into wisp's command checks the policy
// first, so with no caller it does nothing and says so.
func TestEveryRemoveStepChecksThePolicy(t *testing.T) {
	st, cfg := storeAndConfig(t)
	s := removeSteps(st, cfg)
	id := qid.NewOf[qid.Task](time.Now())
	ctx := context.Background()
	for name, step := range map[string]func() error{
		"CaptureSnapshot": func() error { return s.CaptureSnapshot(ctx, id) },
		"ResumeSession":   func() error { return s.ResumeSession(ctx, id) },
		"OpenRepoWindows": func() error { return s.OpenRepoWindows(ctx, id, "backend") },
		"Purge":           func() error { return s.Purge(ctx) },
	} {
		if err := step(); !errors.Is(err, policycheck.ErrNoCaller) {
			t.Errorf("%s with no caller = %v, want ErrNoCaller", name, err)
		}
	}
}
