// Package report applies what a harness reports about a pane: a Claude
// hook (ApplyHook), a wisp pane command (ApplyPane) or a status change
// (Report), and a setup run's: its window's status (SetRunStatus) and its
// end (FinishSetup). wispd applies posted and spooled hooks, pane commands
// and setup runs' moments through it; the check reports through Report.
// Each caller brings its own tmux and ps reads.
//
// SetupConsumers are wispd's readers of setup.failed: status/setup makes
// a failed run's window need you, with a note owed, as of the run's end,
// unless the window shows a newer run or its status changed since (it
// was closed); status/setup-icon then redraws the window's icon.
//
// ApplyHook runs in the caller's transaction and reads neither tmux nor
// ps: the hook's pane, its tags as tmux holds them, its time and the
// agent's process come in. Every change it makes is as of the hook's time,
// so a hook that arrives late changes nothing newer: an agent started
// since keeps going, a pane whose agent ended or moved away since, or
// whose status changed since, gets none, and a status a later change set
// or cleared stays. SessionStart records the pane's agent and its resume
// command, keeping the agent whose token the caller holds; one older than
// the agent's current conversation changes neither; a status event
// changes the pane's status, recording status.changed, whose note
// notify's consumer schedules, and touches its task; SessionEnd ends the
// agent;
// UserPromptSubmit records turn.started and, when someone waits for the
// answer, names the conversation or reminds its agent to (TitleAnswer);
// Stop and StopFailure record turn.ended. The events it records name the hook's agent,
// task and pane as their source. After does what follows the commit: it
// redraws the window's icon and reads the transcript.
//
// ApplyPane applies `wisp pane register`, `seen`, `status` and
// `set-resume` in the caller's transaction, as of the command's time:
// seen marks a done pane idle only while you look at it, status is a hook
// status change, and set-resume records the agent and its resume command
// with the owner process the command read.
//
// Check is one pass of the status check, which wispd runs every 5 s: it
// corrects statuses against Claude's own view, ends the agents of panes
// that are gone, and catches wisp up on a Claude it has heard nothing
// from (LearnAgent), as of when Claude was listed (ReadAt): its
// corrections, starts, ends and conversations are stamped then, so a hook
// that ran after the listing isn't taken for a late one. It tags an
// untagged pane of a wisp session before correcting it. An empty listing
// while ps shows a claude process under a wisp pane is unusable
// (MissedClaude): that pass clears no pane and ends no agent, since it
// can't be told from every Claude quitting at once. ClearExitedOwners forgets
// the resume command of an agent that exited. ResolveTags, PaneInfo and
// LivePanes read tmux panes' tags as qids, re-tagging a pane whose tag
// names no row: the CLI's reading and the check's.
//
// ApplyRouter records the hook router's events in the caller's
// transaction: each block as hook_blocked, its own failure as
// router_error, by the agent open in the router's pane and as of when the
// router ran.
//
// PaneOf reads a pane's tags as its pane's and task's ids and the task's
// name, never re-tagging: wispd's caller check, the CLI's and the hooks
// share it. Tag and Register tag a new pane in a wisp session through a
// Claim and record it. HeldBy and DeadTokens judge agent tokens: the one
// a hook's caller sent, and those Claude's env file holds, by agent id and
// hash.
package report
