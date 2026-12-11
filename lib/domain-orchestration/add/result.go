package add

import (
	"encoding/json"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
)

// Result is what a completed add tells its caller, read from its steps'
// outputs: each repo's setup run, by repo name, and whether keep_stopped
// archived the new worktrees with their stopped task.
type Result struct {
	SetupRuns map[string]int64
	Archived  bool
}

// ResultOf reads r's Result. A step not done gives nothing.
func ResultOf(r run.Run) (Result, error) {
	res := Result{SetupRuns: map[string]int64{}}
	for _, a := range r.Activities {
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
			res.Archived = k.Archived
		}
		if err != nil {
			return res, errs.New(errs.Internal, "reading %s's output: %w", a.Name, err)
		}
	}
	return res, nil
}
