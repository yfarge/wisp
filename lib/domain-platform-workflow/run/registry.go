package run

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/gateway/sqlite"
)

// Workflow is one version of a workflow: its activities, by name. A
// change to its activities that a saved run couldn't follow raises
// Version, and the registry keeps the old version while a build may meet
// its runs.
type Workflow struct {
	Name       string
	Version    int
	Activities map[string]activity.Def // keyed by the name before any ':'; "checkout:backend" is "checkout"
	// Completed, when set, is what follows a run of this workflow that
	// completed, wherever it ran: what the command did after its run,
	// such as add's skill links and its lines. wispd's runner calls it
	// once the run has ended, as the run's caller, with the run's
	// environment, writing to the run's stderr (out) and stdout.
	Completed func(ctx context.Context, st *sqlite.Store, r Run, out, stdout io.Writer)
	// OneAtATime makes wispd's runner execute one run of this workflow at
	// a time: a run started or resumed while another executes waits,
	// queued, for it to end.
	OneAtATime bool
	// Ready, when set, checks a run before it is resumed by hand, as its
	// caller (ctx), what its first activity would check again: a refusal
	// leaves the run as it is.
	Ready func(ctx context.Context, st *sqlite.Store, r Run) error
	// Result, when set, is what a completed run of this workflow did, for
	// its command to say, read from its activities' outputs, by name: a
	// resume's sessions and agents, which wisp resume --all adds up.
	Result func(outputs map[string]json.RawMessage) any
}

// def is the activity a plan's step names; "checkout:backend" is
// "checkout".
func (w Workflow) def(step string) (activity.Def, bool) {
	name, _, _ := strings.Cut(step, ":")
	d, ok := w.Activities[name]
	return d, ok
}

// Step is one activity of a plan, with its arguments, stored as JSON.
type Step struct {
	Name string
	Args any
}

// Plan is a run's activities in order, and the name of its pivot step, ""
// for none. It is saved whole when the run starts.
type Plan struct {
	Steps []Step
	Pivot string // a step's name; "" for none
}

// Registry is the workflows this build can run, by name and version.
type Registry struct {
	byName map[string]map[int]Workflow
}

// NewRegistry holds ws.
func NewRegistry(ws ...Workflow) *Registry {
	r := &Registry{byName: map[string]map[int]Workflow{}}
	for _, w := range ws {
		if r.byName[w.Name] == nil {
			r.byName[w.Name] = map[int]Workflow{}
		}
		r.byName[w.Name][w.Version] = w
	}
	return r
}

// Get is that version of the workflow name.
func (r *Registry) Get(name string, version int) (Workflow, bool) {
	w, ok := r.byName[name][version]
	return w, ok
}

// Latest is the newest version of the workflow name: the one a new run
// uses.
func (r *Registry) Latest(name string) (Workflow, bool) {
	var latest Workflow
	found := false
	for v, w := range r.byName[name] {
		if !found || v > latest.Version {
			latest, found = w, true
		}
	}
	return latest, found
}
