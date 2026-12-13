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

// envFail maps WISP_FAIL_ACTIVITY=<workflow>/<activity>=<fail|conflict|pause|die>
// onto the engine's failpoint, after that activity's Do:
//   - fail: an uncoded failure, tried again as any would be;
//   - conflict: a conflict;
//   - pause: writes <stateDir>/paused-<display id> and waits until a test
//     removes it, so the test can signal the process it started at a
//     known point. Past pauseLimit it fails. A local activity can't
//     pause: its open transaction holds the database's write lock, which
//     every other wisp would wait on.
//   - die: the process kills itself with SIGKILL (die), and leaves its
//     run interrupted: for a wisp a test can't signal, as one an agent
//     runs in a tmux pane. A local activity can't die, as it can't pause.
//
// The variable is read from environ, the run's caller's environment
// (Options.Environ), or from this process's when environ is nil. With the
// variable unset, or naming another activity, it does nothing. Set
// without an =, it fails every activity with an internal error.
func envFail(stateDir string, environ []string) func(r Run, name string, kind activity.Kind) error {
	spec := os.Getenv(failVar)
	if environ != nil {
		spec = ""
		for _, pair := range environ {
			if name, value, _ := strings.Cut(pair, "="); name == failVar {
				spec = value
			}
		}
	}
	if spec == "" {
		return nil
	}
	i := strings.LastIndex(spec, "=")
	if i < 0 {
		return func(Run, string, activity.Kind) error {
			return errs.New(errs.Internal, "%s=%s: want <workflow>/<activity>=<fail|conflict|pause|die>", failVar, spec)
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
		case "die":
			if kind == activity.Local {
				return errs.New(errs.Internal, "failpoint: %s is a local activity: it commits with its checkpoint, so "+
					"dying there leaves nothing half done; die at a checked or unchecked one", where)
			}
			return die(where)
		}
		return errs.New(errs.Internal, "%s=%s: unknown failpoint %q", failVar, spec, what)
	}
}

// die kills this process, by its own pid, with SIGKILL, as a crash or a
// kill -9 would: nothing runs after it, so the run stays as it was, with
// an owner no longer alive. Only main exits wisp otherwise.
func die(where string) error {
	p, err := os.FindProcess(os.Getpid())
	if err == nil {
		err = p.Kill()
	}
	if err != nil {
		return errs.New(errs.Internal, "failpoint: %s couldn't kill this wisp: %w", where, err)
	}
	select {} // SIGKILL is delivered at once; nothing gets here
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
