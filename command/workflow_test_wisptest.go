//go:build wisptest

package command

import (
	"context"
	"path/filepath"

	"wisp/lib/common/errs"
	"wisp/lib/wire"
)

// A test build of wisp (go build -tags wisptest, as builtWisp does) has
// the hidden command _test-run, which has wispd run test/steps (apps/
// wispd's workflows_wisptest.go), so the e2e tests can drive a run
// through Ctrl-C, a restart and a crash.

func init() {
	hidden["_test-run"] = runTestRun
}

const testRunUsage = "usage: wisp _test-run <task> <dir>"

// runTestRun is `wisp _test-run <task> <dir>`: wispd starts test/steps on
// the lock key test:<task>, as whoever runs this, writing its files in
// dir (POST wire.PathTestRun), and this watches it (runThroughWispd).
func runTestRun(args []string) error {
	if len(args) != 2 {
		return errs.UsageText(testRunUsage)
	}
	abs, err := filepath.Abs(args[1])
	if err != nil {
		return err
	}
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	_, err = runThroughWispd(ctx, c, wire.PathTestRun, wire.TestRun{RunCommand: runCommand(), Task: args[0], Dir: abs})
	return err
}
