//go:build wisptest

package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-workflow/activity"
)

// pauseLimit is how long a paused activity waits before it gives up and
// fails, so no paused process outlives its test.
const pauseLimit = 20 * time.Second

// envFail maps WISP_FAIL_ACTIVITY=<workflow>/<activity>=<fail|conflict|pause>
// onto the engine's failpoint, after that activity's Do:
//   - fail: an uncoded failure, tried again as any would be;
//   - conflict: a conflict;
//   - pause: writes <stateDir>/paused-<display id> and waits until a test
//     removes it, so the test can signal the process it started at a
//     known point. Past pauseLimit it fails. A local activity can't
//     pause: its open transaction holds the database's write lock, which
//     every other wisp would wait on.
//
// With the variable unset, or naming another activity, it does nothing.
// Set without an =, it fails every activity with an internal error.
func envFail(stateDir string) func(r Run, name string, kind activity.Kind) error {
	spec := os.Getenv(failVar)
	if spec == "" {
		return nil
	}
	i := strings.LastIndex(spec, "=")
	if i < 0 {
		return func(Run, string, activity.Kind) error {
			return errs.New(errs.Internal, "%s=%s: want <workflow>/<activity>=<fail|conflict|pause>", failVar, spec)
		}
	}
	where, what := spec[:i], spec[i+1:]
	return func(r Run, name string, kind activity.Kind) error {
		if r.Workflow+"/"+name != where {
			return nil
		}
		switch what {
		case "fail":
			return fmt.Errorf("failpoint: %s failed", where)
		case "conflict":
			return errs.New(errs.Conflict, "failpoint: %s found a conflict", where)
		case "pause":
			if kind == activity.Local {
				return errs.New(errs.Internal, "failpoint: %s is a local activity: pausing it would hold the database's write lock; "+
					"pause a checked or unchecked one", where)
			}
			return pause(filepath.Join(stateDir, "paused-"+r.DisplayID), where)
		}
		return errs.New(errs.Internal, "%s=%s: unknown failpoint %q", failVar, spec, what)
	}
}

// pause writes file and waits for it to go.
func pause(file, where string) error {
	if err := os.WriteFile(file, []byte(where+"\n"), 0o600); err != nil {
		return err
	}
	for deadline := time.Now().Add(pauseLimit); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	os.Remove(file)
	return errs.New(errs.Internal, "failpoint: %s paused for %s; gave up", where, pauseLimit)
}
