package wire

import "time"

// The API's words: values both ends of the socket compare, each a copy of
// its domain's, so the apps need not import the domain. wispd's
// TestWireVocabularyMatchesTheDomains keeps each one equal to the
// domain's.

// A pane's status (status.Status), as TaskAgent.Status and
// PaneHook.Status carry it. StatusNone is a pane with no agent reporting.
const (
	StatusNone     = ""
	StatusWorking  = "working"
	StatusNeedsYou = "needs_you"
	StatusDone     = "done"
	StatusIdle     = "idle"
)

// Why a pane needs you (status.Reason*). A failed turn's reason is
// "failed: <error>".
const (
	ReasonApproval    = "approval"
	ReasonQuestion    = "question"
	ReasonFailed      = "failed"
	ReasonSetupFailed = "setup failed"
)

// Where a worktree's setup stands, as TaskSetup.State and SetupState carry
// it (runs.State's String()).
const (
	SetupNotRun    = "not run"
	SetupRunning   = "running"
	SetupSucceeded = "succeeded"
	SetupFailed    = "failed"
	SetupDied      = "died"
)

// HarnessClaude is the name of Claude Code's harness, as an agent start
// and a hook envelope carry it (harness/claude's Adapter.Name).
const HarnessClaude = "claude"

// Where a workflow run is, as Run.State and TaskRun.State carry it
// (run.State).
const (
	RunRunning   = "running"
	RunUndoing   = "undoing"
	RunParked    = "parked"
	RunCompleted = "completed"
	RunCancelled = "cancelled"
	RunFailed    = "failed"
)

// RunInterrupted is the state a running or undoing run reads as when no
// live process owns it (run.Interrupted). It is no run.State: view's
// RunRow and wispd's runner give it in State's place.
const RunInterrupted = "interrupted"

// PruneGone is a prune candidate's state when its worktree's folder is
// gone (prune.Gone).
const PruneGone = "worktree gone"

// DormantAfter is how long a task goes without activity or a commit
// before it is dormant (task.DormantAfter): wisp prune's default age.
const DormantAfter = 30 * 24 * time.Hour

// The usage lines of wisp add, archive, remove and rename. UsageAdd is a
// copy of add.Usage, which add.Prepare gives too; the other three are
// only the CLI's.
const (
	UsageAdd     = `usage: wisp add <task> [base-ref] [--repos a,b] [--about "<outcome>"] [--brief <file>] [--no-attach]`
	UsageArchive = "usage: wisp archive [<task>]"
	UsageRemove  = "usage: wisp remove <task>[/<repo>] [--force | --allow-unpushed] [--delete-branch]"
	UsageRename  = "usage: wisp rename <old> <new> [--branch]"
)

// Harnesses are the names of the harnesses wisp knows, in
// harness.Adapters()'s order: what wisp agent takes.
var Harnesses = []string{"claude"}
