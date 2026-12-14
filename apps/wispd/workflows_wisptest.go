//go:build wisptest

package wispd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"wisp/lib/common/actor"
	"wisp/lib/common/probe"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
)

// testWorkflows are a test build's: test/steps, which POST /v1/test/run
// starts, so the e2e tests can drive a run in wispd through Ctrl-C, a
// failpoint and a restart.
func testWorkflows() []run.Workflow { return []run.Workflow{testSteps()} }

// testStepArgs are a test/steps step's arguments: the file it writes.
type testStepArgs struct {
	File string `json:"file"`
}

// testSteps is test/steps: step1 to step4, checked, each writing its file
// with who ran it (the caller in its context), SECRET_TOKEN and
// WISP_TEST_TOKEN from the run's environment, secret-named variables no
// run stores, and WISP_TEST_MARK, which a run stores, then a line on each
// stream. Its pivot is step3. The probe looks for the file,
// and the undo removes it.
func testSteps() run.Workflow {
	file := func(c activity.Call) (string, error) {
		var a testStepArgs
		if err := json.Unmarshal(c.Args, &a); err != nil {
			return "", err
		}
		return a.File, nil
	}
	step := activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			f, err := file(c)
			if err != nil {
				return nil, err
			}
			by, _ := actor.From(ctx)
			text := fmt.Sprintf("caller=%s task=%s secret=%s token=%s mark=%s\n", by.Kind, by.TaskID,
				stdio.Getenv(ctx, "SECRET_TOKEN"), stdio.Getenv(ctx, "WISP_TEST_TOKEN"), stdio.Getenv(ctx, "WISP_TEST_MARK"))
			if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
				return nil, err
			}
			fmt.Fprintf(c.Out, "wisp: wrote %s\n", f)
			fmt.Fprintf(c.Stdout, "wrote %s\n", f)
			return nil, nil
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			f, err := file(c)
			if err != nil {
				return probe.Unknown, err
			}
			if _, err := os.Stat(f); err == nil {
				return probe.Happened, nil
			}
			return probe.NotHappened, nil
		},
		Undo: func(_ context.Context, c activity.Call) error {
			f, err := file(c)
			if err != nil {
				return err
			}
			if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		},
	}
	return run.Workflow{Name: "test/steps", Version: 1, Activities: map[string]activity.Def{
		"step1": step, "step2": step, "step3": step, "step4": step,
	}}
}
