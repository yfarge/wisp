package add

import (
	"encoding/json"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-setup/runs"
)

// Result is what a completed add tells its caller, read from its steps'
// outputs: each repo's setup run, by repo name; whether an agent's add
// kept its task stopped, as it found it when planned (keep_stopped) or
// while it ran (windows, or setup_window once the session stopped after
// the windows step); and whether the new worktrees were archived
// with that stopped task.
type Result struct {
	SetupRuns   map[string]runs.ID
	KeptStopped bool
	Archived    bool
}

// ResultOf reads r's Result. A step not done gives nothing.
func ResultOf(r run.Run) (Result, error) {
	res := Result{SetupRuns: map[string]runs.ID{}}
	for _, a := range r.Activities {
		if a.State == activity.Done && a.Name == "keep_stopped" {
			res.KeptStopped = true // even with no output, as a probe can't find one
		}
		if a.State != activity.Done || len(a.Output) == 0 || string(a.Output) == "null" {
			continue
		}
		var err error
		switch {
		case strings.HasPrefix(a.Name, "setup:"):
			var s setupOutput
			err = json.Unmarshal(a.Output, &s)
			res.SetupRuns[strings.TrimPrefix(a.Name, "setup:")] = s.Run
		case a.Name == "keep_stopped":
			var k keptOutput
			err = json.Unmarshal(a.Output, &k)
			res.KeptStopped, res.Archived = true, k.Archived
		case a.Name == "windows":
			var w windowsOutput
			err = json.Unmarshal(a.Output, &w)
			res.KeptStopped, res.Archived = res.KeptStopped || w.Kept, res.Archived || w.Archived
		case strings.HasPrefix(a.Name, "setup_window:"):
			var w setupWindowOutput
			err = json.Unmarshal(a.Output, &w)
			res.KeptStopped = res.KeptStopped || w.Kept
		}
		if err != nil {
			return res, errs.New(errs.Internal, "reading %s's output: %w", a.Name, err)
		}
	}
	return res, nil
}
