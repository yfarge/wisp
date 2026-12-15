// Package picker is the task picker and the two tmux commands that go
// with it: `wisp pick` (RunPick), `wisp jump` (RunJump, prefix + N) and
// `wisp tmux-init` (RunTmuxInit, which binds prefix + s and prefix + N).
//
// RunPick follows wispd's watch through client, hands each list to the
// model and view in pick, and acts on the keys: wisp commands take the
// task's name, and tmux its session's. It runs once in the current pane,
// or with --serve for good in the hidden _wisp session, and runs the wisp
// on disk in its place once that changes or wispd answers from another
// build. RunJump switches to the pane waiting longest, as wispd's queue
// has it. Leaving the picker for a task or a pane passes through the
// session it was opened from, so prefix + L never lands on the picker.
//
// It imports no domain but the two Decision 8 allows: domain-agent/caller
// and domain-platform-policy/check, its local check before wispd is
// reached.
package picker
