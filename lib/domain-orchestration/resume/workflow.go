package resume

import (
	"context"
	"encoding/json"
	"io"

	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// Name and Version are the workflow's, as runs store them.
const (
	Name    = "resume"
	Version = 1
)

// Input is the task a resume brings back: its id and its name. Every
// step reads it from the run (activity.Call.Input), and finds the task's
// session again by its id.
type Input struct {
	TaskID task.ID `json:"task_id"`
	Task   string  `json:"task"`
}

// Rebuilt is what the rebuild step did: the session it found or built;
// whether it built it (Built), the session not running; whether it runs
// now; why building it failed, and that error's code; and the agents to
// start. A build that fails is recorded here, not the step's error, so
// the agents it planned still start.
type Rebuilt struct {
	Session string          `json:"session"`
	Built   bool            `json:"built,omitempty"`
	Running bool            `json:"running,omitempty"`
	Error   string          `json:"error,omitempty"`
	Code    string          `json:"code,omitempty"`
	Starts  []agent.ToStart `json:"starts,omitempty"`
}

// Result is a completed resume's result (Workflow.Result): Rebuilt's
// session and what became of it, and what starting its agents did. wisp
// resume says its Error; wisp resume --all adds the results up.
type Result struct {
	Session  string   `json:"session"`
	Built    bool     `json:"built,omitempty"`
	Running  bool     `json:"running,omitempty"`
	Error    string   `json:"error,omitempty"`
	Code     string   `json:"code,omitempty"`
	Resumed  int      `json:"resumed,omitempty"`
	Fresh    []string `json:"fresh,omitempty"`
	Problems []string `json:"problems,omitempty"`
}

// steps are what the resume's activities do outside its records: the
// task's settings and skills, its session, its setup and its agents.
// Each checks the policy first, as the caller ctx carries, and refuses
// with no caller. Tests stand in for them.
type steps struct {
	// Settings writes the task folder's settings and links its skills,
	// saying what it couldn't on out.
	Settings func(ctx context.Context, in Input, out io.Writer) error
	// Rebuild builds the task's session when it isn't running, and tags
	// it; a session that runs is tagged and its panes registered.
	Rebuild func(ctx context.Context, in Input) (Rebuilt, error)
	// Setup runs a failed setup again in a running session.
	Setup func(ctx context.Context, in Input) error
	// Agents starts the agents a rebuild planned (agent.Starts).
	Agents func(ctx context.Context, starts []agent.ToStart) agent.Started
}

// Plan is the same five steps for every resume: the task's settings, the
// pivot, then the task brought back from its archive, its session, a
// failed setup run again, and its agents. The pivot is the first step: a
// resume only goes forward, so a Ctrl-C once it began finishes it. A
// session left without its agents would never get them. Its steps have
// no args: each reads the run's Input.
func Plan() run.Plan {
	var p run.Plan
	for _, name := range []string{"settings", "unarchive", "rebuild", "setup", "agents"} {
		p.Steps = append(p.Steps, run.Step{Name: name})
	}
	p.Pivot = "settings"
	return p
}

// workflow is resume over st, with s for its steps.
func workflow(st *sqlite.Store, s steps) run.Workflow {
	return run.Workflow{Name: Name, Version: Version, Result: result, Activities: map[string]activity.Def{
		"settings":  settings(s),
		"unarchive": unarchive(),
		"rebuild":   rebuild(st, s),
		"setup":     setup(s),
		"agents":    agents(s),
	}}
}

// Each activity's Do checks task/resume first, as the run's caller, so a
// resume its caller may not make is refused at its first step, before
// anything changes.

func inputOf(c activity.Call) (Input, error) {
	var in Input
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return in, errs.New(errs.Internal, "reading a resume's input: %w", err)
	}
	return in, nil
}

// mayResume checks task/resume on the task, as ctx's caller.
func mayResume(ctx context.Context, in Input) error {
	return check.Check(ctx, "task", "resume", check.Facts{Task: string(in.TaskID)})
}

// allowed reads the run's input and checks it may be resumed.
func allowed(ctx context.Context, c activity.Call) (Input, error) {
	in, err := inputOf(c)
	if err != nil {
		return in, err
	}
	return in, mayResume(ctx, in)
}

// settings writes the task's settings and links its skills
// (steps.Settings), again on every resume, so a change to the [task]
// settings, or to wisp's path, or a skill a repo gained, reaches the task
// before its agents start. Safe to do again; nothing to undo. The pivot.
func settings(s steps) activity.Def {
	return activity.Def{
		Kind: activity.Unchecked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			in, err := allowed(ctx, c)
			if err != nil {
				return nil, err
			}
			return nil, s.Settings(ctx, in, c.Out)
		},
	}
}

// unarchiveOutput says whether unarchive brought the task back from its
// archive.
type unarchiveOutput struct {
	WasArchived bool `json:"was_archived,omitempty"`
}

// unarchive brings an archived task back (task.SetArchivedIn) and
// records task_resumed, in the run's transaction. A task that isn't
// archived is left as it is.
func unarchive() activity.Def {
	return activity.Def{
		Kind: activity.Local,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			in, err := allowed(ctx, c)
			if err != nil {
				return nil, err
			}
			was, err := archivedIn(c.Tx, in.TaskID)
			if err != nil || !was {
				return unarchiveOutput{}, err
			}
			if err := task.SetArchivedIn(ctx, c.Tx, in.TaskID, false); err != nil {
				return nil, err
			}
			if err := log.RecordIn(ctx, c.Tx, resumed(in)); err != nil {
				return nil, err
			}
			return unarchiveOutput{WasArchived: true}, nil
		},
	}
}

// resumed is the task_resumed event of the task in.
func resumed(in Input) log.Event {
	return log.Event{Kind: log.TaskResumed, Task: in.Task, TaskID: in.TaskID.Qid()}
}

// archivedIn reports, in tx, whether every worktree of the task is
// archived (task.Archived).
func archivedIn(tx sqlite.Tx, id task.ID) (bool, error) {
	ids, err := members.WorktreesOf(tx, id)
	if err != nil {
		return false, err
	}
	rows, err := worktree.ForIDs(tx, ids)
	if err != nil {
		return false, err
	}
	var ws []worktree.Worktree
	for _, w := range rows {
		ws = append(ws, w)
	}
	return task.Archived(ws), nil
}

// rebuild builds the task's session when it isn't running
// (steps.Rebuild), and records task_resumed when it built it, unless
// unarchive did. A build that fails is in its output, not its error: the
// agents it planned start all the same. Its probe: a session tagged with
// the task's id runs. A rebuild cut short, as when wispd stopped partway,
// starts no agents when the run is resumed: the probe finds the session
// tagged, and the step is done with no output, or the rerun finds it
// running, which plans none. So the session runs without its agents, as
// it did when the old command was killed while it built it; the next
// wisp resume --all after tmux dies restores them.
func rebuild(st *sqlite.Store, s steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			in, err := allowed(ctx, c)
			if err != nil {
				return nil, err
			}
			got, err := s.Rebuild(ctx, in)
			if err != nil {
				return nil, err
			}
			var un unarchiveOutput
			if raw := c.Outputs["unarchive"]; len(raw) > 0 {
				if err := json.Unmarshal(raw, &un); err != nil {
					return nil, errs.New(errs.Internal, "reading unarchive's output: %w", err)
				}
			}
			if got.Built && got.Error == "" && !un.WasArchived {
				if err := log.RecordIn(ctx, st.DB, resumed(in)); err != nil {
					return nil, err
				}
			}
			return got, nil
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			in, err := inputOf(c)
			if err != nil {
				return probe.Unknown, err
			}
			if session.Tagged(in.TaskID.Qid()) != "" {
				return probe.Happened, nil
			}
			return probe.NotHappened, nil
		},
	}
}

// failed is what a step that fails without failing the run did: why,
// and that error's code. setup's output: a run that failed past its pivot
// would park holding the task's lock.
type failed struct {
	Error string `json:"error,omitempty"`
	Code  string `json:"code,omitempty"`
}

// setup runs a failed setup again in a session that was running
// (steps.Setup): a session rebuild built has its setup windows already.
// A setup it can't start again is its output's error, which the run's
// result gives (Result.Error), as wisp resume says it.
func setup(s steps) activity.Def {
	return activity.Def{
		Kind: activity.Unchecked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			in, err := allowed(ctx, c)
			if err != nil {
				return nil, err
			}
			got, err := rebuiltOf(c)
			if err != nil || got.Built {
				return nil, err
			}
			if err := s.Setup(ctx, in); err != nil {
				return failed{Error: err.Error(), Code: string(errs.CodeOf(err))}, nil
			}
			return nil, nil
		},
	}
}

// agents starts the agents rebuild planned (steps.Agents), a few at a
// time. Its probe always says it happened: a run cut short as it started
// them doesn't start them again, so no pane gets a second agent's line.
func agents(s steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			if _, err := allowed(ctx, c); err != nil {
				return nil, err
			}
			got, err := rebuiltOf(c)
			if err != nil {
				return nil, err
			}
			return s.Agents(ctx, got.Starts), nil
		},
		Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.Happened, nil },
	}
}

// rebuiltOf is rebuild's output: none when its probe found the session
// running.
func rebuiltOf(c activity.Call) (Rebuilt, error) {
	var got Rebuilt
	if raw := c.Outputs["rebuild"]; len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &got); err != nil {
			return got, errs.New(errs.Internal, "reading rebuild's output: %w", err)
		}
	}
	return got, nil
}

// result is a completed resume's Result, from rebuild's, setup's and
// agents' outputs: rebuild's error, else setup's. What it can't read is
// left out.
func result(outputs map[string]json.RawMessage) any {
	got, _ := rebuiltOf(activity.Call{Outputs: outputs})
	var started agent.Started
	if raw := outputs["agents"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &started)
	}
	res := Result{Session: got.Session, Built: got.Built, Running: got.Running, Error: got.Error, Code: got.Code,
		Resumed: started.Resumed, Fresh: started.Fresh, Problems: started.Problems}
	var set failed
	if raw := outputs["setup"]; res.Error == "" && len(raw) > 0 && json.Unmarshal(raw, &set) == nil {
		res.Error, res.Code = set.Error, set.Code
	}
	return res
}
