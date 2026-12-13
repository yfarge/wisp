// Package report applies what a harness reports about a pane: a Claude
// hook (ApplyHook), a wisp pane command (ApplyPane) or a status change
// (Report). wispd applies posted and spooled hooks and pane commands
// through it; the CLI's setup window reports through Report. Each caller
// brings its own tmux and ps reads.
//
// ApplyHook runs in the caller's transaction and reads neither tmux nor
// ps: the hook's pane, its tags as tmux holds them, its time and the
// agent's process come in. Every change it makes is as of the hook's time,
// so a hook that arrives late changes nothing newer: an agent started
// since keeps going, a pane whose agent ended or moved away since, or
// whose status changed since, gets none, and a status a later change set
// or cleared stays. SessionStart records the pane's agent and its resume
// command, keeping the agent whose token the caller holds; one older than
// the agent's current conversation changes neither; a status event changes the pane's status, touches its
// task and schedules the note it owes; SessionEnd ends the agent;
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
// PaneOf reads a pane's tags as its pane's and task's ids and the task's
// name, never re-tagging: wispd's caller check, the CLI's and the hooks
// share it. Tag and Register tag a new pane in a wisp session through a
// Claim and record it. HeldBy and DeadTokens judge agent tokens: the one
// a hook's caller sent, and those Claude's env file holds, by agent id and
// hash.
package report
