// Package client is the socket client that the cli, hooks and picker use
// to call wispd.
//
// A call has a budget: the longest it waits, from dialing to reading the
// reply; a budget of 0 has no cap. The client never retries inside a
// budget. Tasks, Task, Runs, Run, Queue, Explain and Config are the reads, and LinkSkills (POST /v1/skills/link) has wispd link every task's skills;
// Task, Run and Explain escape the ref or id they put in the path. StartAgent
// (POST /v1/agents, which `wisp agent` asks) and OwnAgent (POST
// /v1/agents/own, which Claude's SessionStart hook asks) give an agent's
// token. PostHook (POST /v1/hooks/{harness}) gives a hook's envelope, with
// the tokens Claude's env file holds named in Wisp-Held-Tokens, and tells
// a miss (ErrMissed: no daemon, no answer within the budget, 404, 426 or
// 5xx), which the hook spools, from wispd's refusal. PostRouter (POST
// /v1/router) asks wispd about a tool call for the router, and tells a
// miss the same way, as SetupFinished (POST /v1/setup/{id}/finished) does
// for a setup run's end, which its caller spools. Watch (GET
// /v1/runs/{id}?watch) gives a run's updates as they come, with no budget:
// a stream that stops before the run's end is ErrCutShort, and the caller
// reads the run again. WatchTasks (GET /v1/watch), which the picker
// follows, keeps the task list from wispd's snapshot and each change
// after it, and gives the whole list (TaskList) after each, also with no
// budget; the callback must return promptly, since the silence clock runs
// meanwhile. It ends with the stream: ErrCutShort with no stopping frame,
// a *StoppingError when wispd said it stops, ErrStartOver when told to or
// when a frame comes out of order or doesn't decode, and ErrSilent after
// three heartbeats with no frame; each is ErrUnavailable, and the caller
// watches again. Both watches share one way to open a stream. Ensure is
// the one call that waits for the daemon: given a way to have launchd
// start it, it asks until a daemon of this
// build answers, and restarts one of another build when launchd runs this
// wisp, unless this wisp's executable was replaced since it started
// (Launcher.Replaced, comparing the file as wispd's watch does,
// process.FileID): the daemon of the new build is left running, and the
// StaleError says to run the command again. What to do when the daemon
// stays unavailable is the caller's call. HoldLock holds wispd's lock file
// (Paths.Lock): wispd for its whole life, and wisp db restore while it
// restores with wispd down, so no wispd starts meanwhile.
//
// Reach is how an app reaches wispd: its files, its Launcher and how long
// it waits. DefaultReach is wispd in the state folder, run by launchd,
// waited for 2 s; Reach.Daemon (a cli client) and Reach.Ensure (one of the
// kind given) call Ensure and, when wispd can't be reached, give the
// app's error: not installed, no launchd, a StaleError, or not answering
// with the end of wispd's log. KickDetached has launchd start wispd
// without waiting, and KickQuietly is the kick of the hooks, the picker
// and Tab completion: at most once every 2 s, its errors logged to
// hook.log. SpoolHook keeps a hook's envelope wispd missed in the spool,
// for wispd to apply when it starts, and kicks it so: the hooks and a
// setup run's end spool through it. Paths.ReadQueue reads the queue for
// jump and the status line, and kicks on a miss. ReadBudget is how long
// the reads of list, info and workflow wait.
//
// What every app does with wispd's answers is here too. FromWire turns a
// *wire.Error back into the typed error it came from; Refused tells wispd
// refusing a request from a miss, and Missed is wispd not answering: down,
// slow, or of another build's API. AppLog adds a line to an app's log
// (Paths.LogFile: hook.log, beside wispd's log), and never fails its
// caller; DefaultLogFile is that file in the default state folder, for an
// app with no Paths at hand.
package client
