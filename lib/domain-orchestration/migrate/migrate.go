package migrate

import (
	"context"
	"encoding/json"

	"wisp/lib/common/proc"
	"wisp/lib/domain-agent/agent"
	agentconfig "wisp/lib/domain-agent/config"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	repoconfig "wisp/lib/domain-repo/config"
	sessionconfig "wisp/lib/domain-session/config"
	"wisp/lib/domain-session/snapshot"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	worktreeconfig "wisp/lib/domain-worktree/config"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
)

// Name and Version are the workflow's, as runs store them. Migration 20
// writes v1 runs for migrates an older build cut short: its seven steps
// and their kinds are fixed.
const (
	Name    = "migrate"
	Version = 1
)

// Input is what a migrate moves: the task, the name it moves under, the
// terminals to switch to its session once it runs again (those an older
// wisp migrate switched away before the run, for a migrate of its own
// task: stop now switches every terminal itself), and whether its session
// ran when the run started. Every step reads it
// from the run (activity.Call.Input), and works out where the task goes
// from its records (Place).
type Input struct {
	TaskID  task.ID  `json:"task_id"`
	Name    string   `json:"name"`              // the name it moves under
	Clients []string `json:"clients,omitempty"` // terminals to switch back
	// SessionRan is whether the task's tagged session ran when wisp
	// migrate started the run. A stop with no output, cut short, is taken
	// to have stopped it only then (stopped). Migration 20's runs leave it
	// out: each gives stop an output, or leaves stop to run.
	SessionRan bool `json:"session_ran,omitempty"`
}

// Config is what migrate reads of config.toml: each domain's section it
// needs. wispd reads it for each request, and converts it from its own.
// The tasks folder (Task.TasksDir) is where tasks move into, and the old
// root (Worktree.OldRoot) is where a lone worktree's repo folder is left.
type Config struct {
	Task     taskconfig.Section
	Worktree worktreeconfig.Section
	Repo     repoconfig.Section
	Session  sessionconfig.Section
	Agent    agentconfig.Section
}

// agentWindow reports whether a [[windows]] window of this name starts an
// agent: an agent's pane in it, at a lone worktree, goes to its task's
// folder.
func (c Config) agentWindow(name string) bool {
	for _, w := range c.Session.Windows {
		if w.Name == name && c.Agent.IsAgent(w.Command) {
			return true
		}
	}
	return false
}

// Deps are what migrate works with: the store, the config, wisp's path
// (Exe), which a rebuilt session's windows and agents' lines run, Logf,
// for bookkeeping that failed and doesn't fail the migrate, Capturer,
// which saves the running sessions' snapshots (snapshot.Capturer), and
// Procs, the process table, which says which Claude Codes you started
// yourself (nil: process.Procs). Going reports whether a migrate run is
// under way: a live process runs it, or wispd has it queued (nil: none
// is).
type Deps struct {
	Store    *sqlite.Store
	Config   Config
	Exe      string
	Logf     func(format string, args ...any)
	Capturer snapshot.Capturer
	Procs    func() ([]proc.Proc, error)
	Going    func(run.Run) bool
	Watch    agent.Watcher // watches each agent a step resumed
}

// going reports whether r is under way (Deps.Going).
func (d Deps) going(r run.Run) bool { return d.Going != nil && d.Going(r) }

// procs is the process table, none when it can't be read.
func (d Deps) procs() []proc.Proc {
	list := func() ([]proc.Proc, error) { return process.Procs(context.Background()) }
	if d.Procs != nil {
		list = d.Procs
	}
	procs, _ := list()
	return procs
}

// Plan is Decision 20's table, the same for every task: stop its session,
// move its folder, tell git, link Claude's folders, move its records (the
// pivot), write its settings and rebuild its session. Until the records
// move a failure or a cancel undoes it: the folder goes back and the
// session starts again where it was. After, a failure parks it. Its steps
// have no args: each reads the run's Input.
func Plan() run.Plan {
	var p run.Plan
	for _, name := range []string{"stop", "move", "repair", "links", "records", "settings", "rebuild"} {
		p.Steps = append(p.Steps, run.Step{Name: name})
	}
	p.Pivot = "records"
	return p
}

// Workflow is migrate, its activities working with d. wispd executes one
// migrate at a time (OneAtATime): one started or resumed while another
// executes waits its turn. A run resumed by hand checks first that the
// task's session is ready to stop (readyRun), as its stop does.
func Workflow(d Deps) run.Workflow {
	w := workflow(d, d.steps())
	w.OneAtATime = true
	w.Ready = readyRun
	return w
}

// workflow is migrate's activities, with s for what they do outside the
// task's folders and records.
func workflow(d Deps, s steps) run.Workflow {
	return run.Workflow{Name: Name, Version: Version, Activities: map[string]activity.Def{
		"stop":     stop(d, s),
		"move":     move(d),
		"repair":   repair(d),
		"links":    links(d, s),
		"records":  records(d),
		"settings": settings(d, s),
		"rebuild":  rebuild(s),
	}}
}

// Progress is what a migrate run has done, as wisp migrate plans from it:
// the name it moves the task under, whether the task's records moved
// (records, the pivot, is done: only its settings and session are left),
// and whether stop stopped the task's session, which rebuild starts again.
type Progress struct {
	Name           string
	Moved, Stopped bool
}

// ProgressOf reads r's progress: r is a migrate run. A stop a probe found
// done stopped the session only when it ran when the run started
// (stopped).
func ProgressOf(r run.Run) (Progress, error) {
	in, err := inputOf(activity.Call{Input: r.Input})
	if err != nil {
		return Progress{}, err
	}
	p := Progress{Name: in.Name}
	for _, a := range r.Activities {
		if a.State != activity.Done {
			continue
		}
		switch a.Name {
		case "records":
			p.Moved = true
		case "stop":
			if p.Stopped, _, _, err = stopped(activity.Call{Outputs: map[string]json.RawMessage{"stop": a.Output}}, in); err != nil {
				return Progress{}, err
			}
		}
	}
	return p, nil
}
