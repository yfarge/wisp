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
	var tasks wire.Tasks
	err := c.Do(ctx, budget, http.MethodGet, wire.PathTasks, nil, &tasks)
	return tasks, err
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

// Queue is GET /v1/queue: the sessions waiting on you, as the status line
// prints them and wisp jump goes to them.
func (c *Client) Queue(ctx context.Context, budget time.Duration) (wire.Queue, error) {
	var out wire.Queue
	err := c.Do(ctx, budget, http.MethodGet, wire.PathQueue, nil, &out)
	return out, err
}

// Explain is GET /v1/explain/{ref}: the panes ref names (a tmux pane id,
// a pane's display id or qid, or a task), with their recent status
// events, as wisp explain shows them. The ref goes escaped, so a %N is
// one part of the path.
func (c *Client) Explain(ctx context.Context, budget time.Duration, ref string) (wire.Explain, error) {
	var out wire.Explain
	err := c.Do(ctx, budget, http.MethodGet, wire.PathExplain+url.PathEscape(ref), nil, &out)
	return out, err
}

// Config is GET /v1/config: config.toml as wispd reads it now, with its
// warnings, or the error that it doesn't decode.
func (c *Client) Config(ctx context.Context, budget time.Duration) (wire.ConfigReport, error) {
	var out wire.ConfigReport
	err := c.Do(ctx, budget, http.MethodGet, wire.PathConfig, nil, &out)
	return out, err
}

// LinkSkills is POST /v1/skills/link: wispd links every task's skills and
// names the tasks that linked something or warned.
func (c *Client) LinkSkills(ctx context.Context, budget time.Duration) (wire.SkillsLinked, error) {
	var out wire.SkillsLinked
	err := c.Do(ctx, budget, http.MethodPost, wire.PathLinkSkills, nil, &out)
	return out, err
}
