//go:build wisptest

package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// A test build of wisp (go build -tags wisptest, as builtWisp does) has
// the workflow test/steps and the hidden command _test-run, which starts
// it, so the e2e tests can drive a run through Ctrl-C, a kill and a
// hand-off. wispd runs test/steps too (apps/wispd's
// workflows_wisptest.go): _test-run sends it there, and a command
// resumes, cancels and abandons a run of it through wispd.

func init() {
	testWorkflows = append(testWorkflows, testSteps)
	hidden["_test-run"] = runTestRun
	inWispd["test/steps"] = true
}

// testStepArgs are a test/steps step's arguments: the file it writes.
type testStepArgs struct {
	File string `json:"file"`
}

// testSteps is test/steps: step1 to step4, checked, each writing its file
// with who ran it (the caller in its context) and WISP_TEST_TOKEN, a
// secret-named variable no run stores. Its pivot is step3. The probe
// looks for the file, and the undo removes it.
func testSteps(*sqlite.Store, *config.Config) run.Workflow {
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
			text := fmt.Sprintf("caller=%s task=%s token=%s\n", by.Kind, by.TaskID, os.Getenv("WISP_TEST_TOKEN"))
			if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
				return nil, err
			}
			fmt.Fprintf(c.Out, "wisp: wrote %s\n", f)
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

const testRunUsage = "usage: wisp _test-run <task> <dir> [--here] [--hand-off]"

// runTestRun is `wisp _test-run <task> <dir> [--here] [--hand-off]`: it
// starts test/steps on the lock key test:<task>, as whoever runs it,
// writing its files in dir. wispd runs it (POST wire.PathTestRun), and
// this watches it (runThroughWispd). With --here it runs here, as stage 6
// ran every run, or hands it off with --hand-off, which implies --here:
// the stage-6 tests of the hand-off, a kill and the third Ctrl-C, until
// the CLI's own runs go.
func runTestRun(args []string) error {
	args, off := takeFlag(args, "--hand-off")
	args, here := takeFlag(args, "--here")
	if len(args) != 2 {
		return errs.UsageText(testRunUsage)
	}
	name, dir := args[0], args[1]
	if !here && !off {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		ctx := context.Background()
		c, err := daemon(ctx)
		if err != nil {
			return err
		}
		_, err = runThroughWispd(ctx, c, wire.PathTestRun, wire.TestRun{RunCommand: runCommand(), Task: name, Dir: abs})
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	plan := run.Plan{Pivot: "step3"}
	for _, s := range []string{"step1", "step2", "step3", "step4"} {
		plan.Steps = append(plan.Steps, run.Step{Name: s, Args: testStepArgs{File: filepath.Join(dir, s)}})
	}
	key := "test:" + name
	ctx := context.Background()
	r, err := startRun(ctx, st, cfg, currentActor(st), run.Begin{
		Workflow: "test/steps", Plan: plan, LockKey: key, TaskID: qid.Qid(key), Task: name,
	})
	if err != nil {
		return err
	}
	e, err := newEngine(st, cfg, os.Stderr)
	if err != nil {
		return err
	}
	if off {
		return handOff(e, r)
	}
	_, err = runForeground(ctx, e, r.ID)
	return err
}
