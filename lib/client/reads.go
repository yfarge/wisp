package client

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"wisp/lib/wire"
)

// Tasks is GET /v1/tasks: every task, in the order the picker shows them.
func (c *Client) Tasks(ctx context.Context, budget time.Duration) (wire.Tasks, error) {
	var out wire.Tasks
	err := c.Do(ctx, budget, http.MethodGet, wire.PathTasks, nil, &out)
	return out, err
}

// Task is GET /v1/tasks/{ref}: the task ref names, as wisp info takes it,
// or with ref "" the caller's own. The ref goes escaped, so a <task>/<repo>
// is one part of the path.
func (c *Client) Task(ctx context.Context, budget time.Duration, ref string) (wire.TaskInfo, error) {
	var out wire.TaskInfo
	err := c.Do(ctx, budget, http.MethodGet, wire.PathTask+url.PathEscape(ref), nil, &out)
	return out, err
}

// Runs is GET /v1/runs: the unfinished runs, and with all the ended ones
// too, newest first.
func (c *Client) Runs(ctx context.Context, budget time.Duration, all bool) (wire.Runs, error) {
	path := wire.PathRuns
	if all {
		path += "?all=1"
	}
	var out wire.Runs
	err := c.Do(ctx, budget, http.MethodGet, path, nil, &out)
	return out, err
}

// Run is GET /v1/runs/{id}: the run id names, by its qid or display id.
func (c *Client) Run(ctx context.Context, budget time.Duration, id string) (wire.Run, error) {
	var out wire.Run
	err := c.Do(ctx, budget, http.MethodGet, wire.PathRun+url.PathEscape(id), nil, &out)
	return out, err
}
