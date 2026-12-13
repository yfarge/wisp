//go:build wisptest

package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"

	"wisp/apps/wispd/internal/runner"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/run"
)

// PathTestRun starts test/steps, in a test build only.
const PathTestRun = "/v1/test/run"

// TestRun is POST /v1/test/run's body: test/steps on the lock key
// test:<Task>, writing its files in Dir, with the client's environment
// and -v.
type TestRun struct {
	Task    string   `json:"task"`
	Dir     string   `json:"dir"`
	Env     []string `json:"env"`
	Verbose bool     `json:"verbose"`
}

// TestRunStarted is its reply: the run's id, to watch.
type TestRunStarted struct {
	ID string `json:"id"`
}

// testRoutes are a test build's: POST /v1/test/run, which starts
// test/steps (apps/wispd's workflows_wisptest.go) as the caller, its
// steps step1 to step4, its pivot step3, with the config loaded for the
// request.
func (d Deps) testRoutes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{http.MethodPost + " " + PathTestRun: d.testRun}
}

func (d Deps) testRun(w http.ResponseWriter, r *http.Request) {
	var in TestRun
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Task == "" || in.Dir == "" {
		d.reply(w, nil, errs.New(errs.Usage, "a test run needs a task and a folder"))
		return
	}
	if d.Runner == nil || d.LoadConfig == nil {
		d.reply(w, nil, errs.New(errs.Internal, "this wispd runs no workflows"))
		return
	}
	cfg, err := d.LoadConfig()
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	if err := os.MkdirAll(in.Dir, 0o700); err != nil {
		d.reply(w, nil, err)
		return
	}
	plan := run.Plan{Pivot: "step3"}
	for _, s := range []string{"step1", "step2", "step3", "step4"} {
		plan.Steps = append(plan.Steps, run.Step{Name: s, Args: map[string]string{"file": filepath.Join(in.Dir, s)}})
	}
	key := "test:" + in.Task
	id, err := d.Runner.Start(r.Context(), run.Begin{
		Workflow: "test/steps", Plan: plan, LockKey: key, TaskID: qid.Qid(key), Task: in.Task, Env: in.Env,
	}, runner.Command{Config: cfg, Verbose: in.Verbose})
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	d.reply(w, TestRunStarted{ID: string(id.Qid())}, nil)
}
