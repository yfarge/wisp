package migrate

import (
	"context"
	"encoding/json"

	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// Name and Version are the workflow's, as runs store them. Migration 20
// writes v1 runs for migrates cut short before runs: its seven steps and
// their kinds are fixed.
const (
	Name    = "migrate"
	Version = 1
)

// Input is what a migrate moves: the task, the name it moves under, the
// terminals to switch to its session once it runs again (those wisp
// migrate switched away before the run, for a migrate of its own task),
// and whether its session ran when the run started. Every step reads it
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

// Config is what every run of migrate reads: the tasks folder the task
// moves into, the old root a lone worktree's repo folder is left in,
// which windows run agents (whose panes at a lone worktree go to its task
// folder), and wisp's database, the task's records.
type Config struct {
	TasksDir, OldRoot string
	AgentWindow       func(window string) bool
	Store             *sqlite.Store
}

// Steps are what stays in wisp's command until the daemon (Decision 16).
// Each checks the policy first, as the caller ctx carries, and refuses
// with no caller; ClientsOn, a read, alone takes no caller.
type Steps struct {
	// CaptureSnapshot saves the task's running session, so ResumeSession
	// can rebuild it as it was.
	CaptureSnapshot func(ctx context.Context, taskID task.ID) error
	// ClientsOn lists the terminals showing a session.
	ClientsOn func(session string) []string
	// SwitchAway moves a terminal off its session, so stopping the
	// session doesn't detach it. It errors only when the policy refuses
	// or there is no caller: a terminal it can't switch, such as one
	// closed since, is no error. The workflow prints any other error as a
	// warning, as wisp migrate does today.
	SwitchAway func(ctx context.Context, client string) error
	// SwitchBack switches terminals to a session; the workflow passes one
	// at a time. It returns tmux's error for a terminal it can't switch,
	// such as one closed since. The workflow prints any error that isn't
	// a refusal or "no caller" as a warning, so such a terminal never
	// fails nor parks a migrate.
	SwitchBack func(ctx context.Context, clients []string, session string) error
	// ResumeSession rebuilds the task's stopped session from its
	// snapshot, where its records say it is, as wisp resume does.
	ResumeSession func(ctx context.Context, taskID task.ID) error
	// LinkConversations links Claude's folders for the task's
	// conversations in from to their new place: folder, and to when that
	// isn't folder (a lone worktree's agents ran in it).
	LinkConversations func(ctx context.Context, taskID task.ID, from, to, folder string) error
	// Settings writes the task's .claude/settings.json in folder, and
	// links its skills.
	Settings func(ctx context.Context, taskID task.ID, folder string) error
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

// Workflow is migrate, with c for what every run reads and s for the
// steps that stay in wisp's command.
func Workflow(c Config, s Steps) run.Workflow {
	return run.Workflow{Name: Name, Version: Version, Activities: map[string]activity.Def{
		"stop":     stop(c, s),
		"move":     move(c),
		"repair":   repair(c),
		"links":    links(c, s),
		"records":  records(c),
		"settings": settings(c, s),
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
			if p.Stopped, _, err = stopped(activity.Call{Outputs: map[string]json.RawMessage{"stop": a.Output}}, in); err != nil {
				return Progress{}, err
			}
		}
	}
	return p, nil
}
