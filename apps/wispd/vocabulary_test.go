package wispd

import (
	"slices"
	"testing"
	"time"

	"wisp/lib/domain-agent/harness"
	claudeh "wisp/lib/domain-agent/harness/claude"
	addtask "wisp/lib/domain-orchestration/add"
	pruneplan "wisp/lib/domain-orchestration/prune"
	"wisp/lib/domain-orchestration/view"
	wfrun "wisp/lib/domain-platform-workflow/run"
	setupruns "wisp/lib/domain-setup/runs"
	panestatus "wisp/lib/domain-status/status"
	tasks "wisp/lib/domain-task/task"
	"wisp/lib/wire"
)

// wire's words are copies of the domains' (Decision 6), so the apps can
// use them without importing a domain. This pin keeps each copy its
// domain's: wispd may import both. It checks only the constants it lists,
// so a state added to a domain needs a line here too.
func TestWireVocabularyMatchesTheDomains(t *testing.T) {
	for _, c := range []struct{ name, wire, domain string }{
		{"HarnessClaude", wire.HarnessClaude, claudeh.Adapter{}.Name()},
		{"StatusNone", wire.StatusNone, string(panestatus.None)},
		{"StatusWorking", wire.StatusWorking, string(panestatus.Working)},
		{"StatusNeedsYou", wire.StatusNeedsYou, string(panestatus.NeedsYou)},
		{"StatusDone", wire.StatusDone, string(panestatus.Done)},
		{"StatusIdle", wire.StatusIdle, string(panestatus.Idle)},
		{"ReasonApproval", wire.ReasonApproval, panestatus.ReasonApproval},
		{"ReasonQuestion", wire.ReasonQuestion, panestatus.ReasonQuestion},
		{"ReasonFailed", wire.ReasonFailed, panestatus.ReasonFailed},
		{"ReasonSetupFailed", wire.ReasonSetupFailed, panestatus.ReasonSetupFailed},
		{"SetupNotRun", wire.SetupNotRun, setupruns.NotRun.String()},
		{"SetupRunning", wire.SetupRunning, setupruns.Running.String()},
		{"SetupSucceeded", wire.SetupSucceeded, setupruns.Succeeded.String()},
		{"SetupFailed", wire.SetupFailed, setupruns.Failed.String()},
		{"SetupDied", wire.SetupDied, setupruns.Died.String()},
		{"RunRunning", wire.RunRunning, string(wfrun.Running)},
		{"RunUndoing", wire.RunUndoing, string(wfrun.Undoing)},
		{"RunParked", wire.RunParked, string(wfrun.Parked)},
		{"RunCompleted", wire.RunCompleted, string(wfrun.Completed)},
		{"RunCancelled", wire.RunCancelled, string(wfrun.Cancelled)},
		{"RunFailed", wire.RunFailed, string(wfrun.Failed)},
		{"PruneGone", wire.PruneGone, pruneplan.Gone},
		{"UsageAdd", wire.UsageAdd, addtask.Usage},
	} {
		if c.wire != c.domain {
			t.Errorf("wire.%s = %q, its domain's is %q", c.name, c.wire, c.domain)
		}
	}
	if wire.DormantAfter != tasks.DormantAfter {
		t.Errorf("wire.DormantAfter = %s, task.DormantAfter = %s", wire.DormantAfter, tasks.DormantAfter)
	}
	var names []string
	for _, a := range harness.Adapters() {
		names = append(names, a.Name())
	}
	if !slices.Equal(wire.Harnesses, names) {
		t.Errorf("wire.Harnesses = %q, harness.Adapters() are %q", wire.Harnesses, names)
	}
}

// A running run with no live owner reads as interrupted: view's word,
// which wispd's runner and the apps compare as wire.RunInterrupted. No
// run.State holds it, so the pin is what Assemble gives.
func TestWireRunInterruptedIsViewsWord(t *testing.T) {
	id := tasks.ID("a")
	f := view.Facts{
		Tasks: map[tasks.ID]tasks.Task{id: {ID: id, Name: "a", Folder: "/tasks/a"}},
		Runs:  map[tasks.ID]wfrun.Run{id: {ID: "r", DisplayID: "r1", Workflow: "add", State: wfrun.Running}},
	}
	items := view.Assemble(f, time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC))
	if len(items) != 1 || items[0].Run.State != wire.RunInterrupted {
		t.Errorf("an ownerless running run's items = %+v, want one whose run is %q", items, wire.RunInterrupted)
	}
}
