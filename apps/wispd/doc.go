// Package wispd is the wispd daemon, which the wisp binary runs as
// `wisp _daemon`. Run keeps it to one per user, opens the store and
// migrates it before it listens (internal/compose), reads config.toml,
// serves its socket, applies the hook spool, and returns ErrRestart when
// wisp's executable, the socket file or wisp.db's file changes, or a client
// asks it to (POST /v1/restart), so launchd starts it again. Only wispd
// opens the store: every command reads and writes through it, and wisp db
// restore restores with wispd down, holding wispd's lock
// (client.HoldLock) so no wispd starts meanwhile. As it starts, once
// config.toml is read, it imports the old JSON records in
// Options.LegacyDir and adopts the worktrees under worktree_dir with no
// record (compose.ImportLegacy), logging what it did. With no wisp.db it
// makes one, unless backups/ holds copies: then wisp.db was moved aside
// to be restored, and Run fails to start, logging why, rather than make
// an empty one hooks would write into.
//
// config.toml is decoded by internal/config, wispd's own: each domain
// decodes its section, and only wispd reads the file (compose.LoadConfig,
// compose.ReadConfig, and RunPurge for the trash's folders).
//
// It runs the event consumers with a consumer.Dispatcher: first the setup
// consumers, status/setup, which makes a failed setup run's window need
// you, and status/setup-icon, which redraws its icon; then
// Options.Consumers, and with a Notifier the note consumers,
// status/notify, which schedules the note a status.changed owes, and
// desktop, which posts each notification.requested, best effort. A
// consumer's name is its place in the log: a new one starts at the end.
// Each consumer gets its place before the first drain, so what the drain
// writes is handed on; one that can't be placed is tried again, and wispd
// doesn't start without them all. The dispatcher passes every 1 s, for
// other processes' writes, and when wispd's own writes wake it
// (api.Deps.Wake, the hooks' apply, the runner, the drain and the
// chores), and that wake pokes the task watch too (below); a Deliver gets
// its consumer's timeout, so one that hangs holds up neither the others
// nor a stop.
//
// Its chores (internal/chores, Decision 38) run on one scheduler, each on
// its own timer and one run at a time, logging an error once while it
// lasts: the status check every 5 s (report.Check, the snapshots,
// forgetting the resume command of an agent that exited), which reads
// tmux, ps and `claude agents --json` with no transaction open, and logs
// a listing the check can't use (report.Check.MissedClaude) once while it
// lasts; the notify chore every 250 ms, which records
// notification.requested for the notes due (notify.Deliver); the events
// chore at start and hourly, which deletes the agent activity
// (status.changed, turn.started, turn.ended, notification.requested) more
// than a week old that every consumer wispd runs has passed, never the
// newest event, the hook inbox's ids more than a week old, and the tool
// calls that ended or timed out more than a day ago (none: nothing
// records a tool call, so tool_call stays empty); the purge at start,
// hourly and when a remove, an add or a migrate pokes it, which runs wisp
// _purge (RunPurge, in this package, which main runs) as wispd's child at
// background priority and waits for it, up to an hour, then stops it; the
// daily backup at start and hourly, which takes backups/wisp-<date>.db
// once a day and keeps seven; the snapshots, 500 ms after the last POST
// /v1/snapshot (wisp snapshot, from tmux's hooks), and as wispd stops
// when one was asked for; the status history at start and hourly, which
// keeps seven days; the run sweep at start and hourly, which deletes the
// runs that ended more than 30 days ago; the config reload, which looks
// at config.toml every 2 s and, when its inode or modification time
// changed, reads it again: what decodes is the config wispd's reads,
// composer and chores use from then on, and what doesn't keeps the
// previous one, is logged once and GET /v1/doctor shows it, and after
// each read of a changed file, good or bad, it pokes the task watch
// (chores.Reload.Changed); and wispd.log's rotation at start and daily,
// which copies a log past 10 MB to wispd.log.1 and truncates it, so
// launchd's open file stays the log. A poke before the scheduler starts,
// as a resumed remove makes, is kept for it. As wispd stops, it waits for
// each chore's run in flight its StopWait at most: 2 s, the purge's 3 s
// (past its SIGKILL) and the backup's 10 s (VACUUM INTO can't be cut
// short; a backup's temp file left over an hour is removed by a later
// backup). Then it logs `<chore>: the run in flight didn't return within
// <its StopWait>; stopping without it` and goes on stopping. The status
// pass's and the snapshots' tmux and ps calls, and the task watch read's
// tmux call, end with wispd's serving context, which kills them
// (SIGKILL); the snapshot taken as wispd stops gets a context that ends
// after its StopWait. A status pass cut short this way runs no check. In
// a test build, WISP_TEST_CHORES=manual turns the dispatcher's, the
// chores' and the task watch's timers off (a poke still runs a chore, and
// still makes the task watch read), unless WISP_TEST_WATCH_TASK_EVERY (a
// duration) sets the task watch's; and POST /v1/test/chores/status,
// /v1/test/chores/notify, /v1/test/chores/snapshot and
// /v1/test/chores/config run a chore once. A production build ignores
// WISP_TEST_CHORES and WISP_TEST_WATCH_TASK_EVERY and serves none of
// them.
//
// It serves reads (internal/api): GET /v1/tasks, every task's item as
// view.Assemble gives it; GET /v1/watch, the task watch (below); GET
// /v1/tasks/{ref}, the task a command's argument names (task.Resolve, in
// one read-only transaction, with the caller's Wisp-Cwd and the tmux
// session of its Wisp-Tmux-Pane, asked only when its Wisp-Tmux-Socket is
// wispd's own tmux server); GET /v1/runs (?all=1 for the ended ones too)
// and GET /v1/runs/{id}, where a run whose owner is gone reads as
// interrupted; GET /v1/queue, the sessions waiting on you, which `wisp
// status-line` prints and `wisp jump` goes to; GET /v1/explain/{ref}, a
// pane's status and its recent status events, which `wisp explain`
// prints; GET /v1/config, config.toml as it reads at the request (never
// the config chore's copy): the tasks folder and the warnings that `wisp
// list`, `wisp info` and `wisp install-hooks` say, or the decoder's error
// when it doesn't decode; POST /v1/skills/link, which links every task's
// skills for `wisp install-hooks` and answers the tasks that changed or
// warned (an agent is refused, as install-hooks refuses one); and GET
// /v1/doctor, which `wisp doctor` prints: wispd's version, the schema it
// runs, the parked and interrupted runs, the failing event consumers, and
// a config.toml that no longer decodes. A failure answers as wire.Error
// with its errs code, and a read that finds the database damaged gives
// the recovery steps. A tmux error while reading is logged once for each
// change of its text.
//
// GET /v1/watch is the task watch (internal/taskwatch), which the
// picker follows: it reads nothing else. It answers newline-delimited JSON
// (wire.WatchFrame): a snapshot of every task's row, as GET /v1/tasks
// gives it, from a read begun after the request; then a change each time
// a read finds a row, the order, the config's error or the read's error
// different; and a heartbeat after 15 s with no frame. Every frame
// carries wispd's epoch, 16 hex characters new each time wispd starts,
// and a seq that counts the changes. One hub reads for every watcher,
// with the reads' composer (Gather, then Assemble) and the config chore's
// error. It starts before wispd serves, and reads only while someone
// watches: a new watcher's read starts at once; after that, 100 ms after
// the first poke and at least 250 ms after the last read began, one read
// at a time. A poke with nobody watching reads nothing. wispd pokes it
// with every wake: a
// hook's apply, the API's writes (a non-dry import included), each of a
// run's commits, a drain that applied something, each pass of the status
// chore and each note the notify chore asks for. It pokes it too after
// each dispatcher pass in which a consumer was handed an event
// (consumer.Dispatcher.AfterHandled), on each POST /v1/snapshot, and
// after each read of a changed config.toml. While anyone watches, the hub
// also reads every 2 s (Options.WatchTaskEvery), for what pokes nothing:
// a session killed with tmux, a branch checked out, a worktree folder
// deleted, setup's lock, a lockfile, a task turning dormant, an agent
// whose resume failed, which wispd marks failed and starts fresh
// (agent.ResumeFailed), and the run sweep. A watcher whose queue of 64
// frames is full gets a start-over frame ("fell behind"), and its stream
// ends. As wispd stops, once its runs are released and before the server
// stops serving, each watcher gets a stopping frame with the reason
// wispd's log gives, or "wispd stopped" when ctx ended and the hub, which
// ends with it, saw that first. A read that fails keeps the last rows,
// with its error, logged once while it lasts; a read over 500 ms is
// logged at most once a minute.
//
// Each of those routes passes the edge, which decides who is calling when
// a handler first asks (actor.From), once a request: caller.Decide, from
// the caller's token (Wisp-Agent), Wisp-AI-Agent, its pid's processes and
// the panes of wispd's tmux server, adding an agent's task scope. A
// Claude among the caller's parents with no pane of wispd's server on the
// way (another tmux server, a terminal, an IDE) makes an agent with no
// task. A pane hint counts only when its socket is wispd's server. A
// caller the process table no longer lists has gone: an agent with no
// task. A command you type with ! in Claude runs under that agent's
// Claude, so it is the agent's, as any command Claude runs: wispd records
// no tool calls to tell the two apart (the 7b plan's Decision 37).
// Health, version and restart don't pass it. POST /v1/agents, which
// `wisp agent` asks, starts the agent of a pane of a wisp task's session on
// wispd's server, tagging and registering the pane when wisp hasn't yet,
// and gives a token for it, keeping only its hash, stored as the agent
// starts; agents may not ask it (agent/start). POST /v1/agents/own gives a
// token for the open agent of the caller's own pane, which Decide finds
// from its processes, to a caller that sent none, when that agent holds
// none (conflict otherwise).
//
// POST /v1/hooks/{harness} applies a hook's envelope (internal/hooks,
// through domain-status/report) and answers what the hook prints, with,
// for a SessionStart, which of the tokens Claude's env file holds
// (Wisp-Held-Tokens, agent ids and hashes only) no longer hold. It never
// decides who is calling: the envelope says, and a token the request sent
// keeps its agent. The apply isn't cancelled when the hook gives up, and
// the transcript is read after the answer. Spooled envelopes apply the
// same way (Options.Apply defaults to hooks.ApplyAll), each in its own
// transaction and once: hook_inbox holds every id applied, so a hook that
// posted and then spooled applies once. An envelope that fails on its own,
// a spooled one of another harness included, is logged and counts as
// applied, and a posted one is answered with its error, which the hook
// reports; one of a newer format stays in the spool for a newer wispd. A
// hook dropped because its pane can't be confirmed is logged with the
// reason. An envelope with no time is taken as of its arrival, and one
// from a clock ahead of wispd's as of now. Neither path logs a token. The
// hook router's envelopes (harness router) are its blocks and its own
// failures, which wispd records as hook_blocked and router_error by the
// agent open in the router's pane, and a PostToolUse wispd didn't answer,
// which records nothing.
//
// It executes workflow runs (internal/runner). A run starts as the
// request's caller, with the request's environment less WISP_FORBID_STORE,
// and the config loaded for the request; Start returns once the run is
// stored, and the run executes in a goroutine on the runner's own context,
// never the request's, with an engine of its own: its activities' git,
// scripts and spawned processes get the run's environment, and their lines
// go to the run's broadcast, each with its stream (stdout or stderr).
// After each commit the runner shows the run's state to its watchers and
// wakes the dispatcher. A run that completed then gets its workflow's
// Completed. GET /v1/runs/{id}?watch streams a run's updates as
// newline-delimited JSON (wire.RunUpdate): for a run executing here, every
// line and state since its execution began, then each new one, then its
// end; for one whose execution here ended in the last 60 s
// (runner.Deps.KeepEnded), the same, kept, so a client that posts a start
// and then opens the watch sees every line of a quick run; for one that
// has ended or is parked otherwise, its state and its end at once; for one
// running elsewhere or with no owner, its state as it changes, polled
// every 250 ms. A line goes to the watchers once it ends, at a \n or a \r
// (a line ended at a \r alone is marked Redraw, once the next byte shows
// it), and an execution keeps its last 10000 updates for a watcher that
// comes late. A watcher that goes leaves the run going. When wispd
// restarts it keeps serving while each run finishes its current activity
// and is left running with no owner, for the next wispd, and refuses new
// runs (conflict: wispd is restarting; try again in a moment); once its
// context ends, before or during that wait, it waits 5 s at most
// (Options.ReleaseWait). After its stop line it closes the store, whose
// last checkpoint a busy disk can hold up for seconds; a test build's
// wispd started with WISP_TEST_STORE_CLOSE_WAIT=<duration> waits that long
// first, standing in for such a close. A watch of a run it has released gets no update
// until wispd stops serving, which cuts it short: the watcher reads the
// run again from the next wispd. Its headers go at once, so the watcher
// doesn't wait for them in vain. A run's lines go only to its watchers,
// and are kept no longer than 60 s after its execution ends (none for a
// run released to restart): wispd's log has a line for each run it
// resumes, leaves or stops to restart, never a run's own lines, and wisp
// workflow show reads each activity's state and error from the store.
//
// POST /v1/runs/{id}/resume, cancel and abandon act on a run of a
// workflow wispd runs, each checked as the caller (workflow/resume,
// workflow/cancel; workflow/abandon, the user's alone, whatever the run),
// each taking a wire.RunCommand: the caller's environment and -v. resume
// executes a parked or interrupted run again, with its stored environment
// and the resumer's secret-named variables, and answers wire.Started, to
// watch. cancel sends Cancel to a run executing here, whose engine says
// on the run's stream that it cancels, or, past its pivot, that it
// finishes, and answers the run as it was, or the conflict of one past
// its pivot; a run another process runs, or one wispd has released to
// restart, is asked to cancel, and its owner or the next wispd undoes it;
// a parked or interrupted run is undone in an execution of its own, to
// watch. abandon ends a run past its pivot failed, undoing
// nothing, and answers it as it ends. A run of a workflow or version wispd
// doesn't run, as a newer build's once an older one is installed again,
// is a conflict (wispd doesn't run <workflow> v<n>). Every workflow runs
// in wispd: no wisp command runs one itself.
//
// When it starts, after the start drain and before it serves, wispd
// executes again every running or undoing run of a workflow it runs whose
// owner has stopped, the ones the last wispd left included
// (runner.ResumeUnfinished), logging `wispd: resuming <display id>
// (<workflow> of <task>)` for each. Each runs as its stored caller, its
// scope worked out again before each activity, so an agent's run on a task
// that has left its task's scope is refused and parks; and with its stored
// environment, which holds no secret-named variable: none is added. A run
// stored with no environment gets wispd's own, less every secret-named
// variable and an agent's variables. A parked run waits for you, and a run
// of a workflow or version wispd doesn't run is left as it is, and logged
// (wispd: leaving <display id> (<workflow> of <task>): this wispd doesn't
// run <workflow> v<n>). A run an older build left, interrupted, or handed
// off to its `wisp _run`, which this build doesn't have, and so released
// with no owner, is resumed the same way. A test build's wispd started
// with WISP_TEST_RESUME=manual resumes nothing as it starts
// (Options.ManualResume), so a test can see a run as it stored it. A start
// that meets an interrupted run holding its task resumes that run the same
// way and is told the task is busy (conflict: <task> is busy). A run whose
// execution here stopped on an error of the engine's own, such as a failed
// write, is released, so it reads as interrupted and the next start or
// resume finishes it, rather than stay held by this wispd until it
// restarts. The registry holds add, remove, archive, rename, migrate and
// resume (compose.Workflows, with wisp's path, wispd's log, and the
// watcher of each agent a run resumes, whose goroutines end before the
// store closes); in a test build it has test/steps too, which POST
// /v1/test/run starts, and WISP_FAIL_ACTIVITY comes from the request's
// environment.
//
// POST /v1/tasks/add is wisp add (wire.AddTask): with the config loaded
// for the request, it pokes the purge chore, which finishes what a remove
// left in the trash, then checks and plans the add as the caller, in the
// folder the Wisp-Cwd header names, its git reads with the request's
// environment (add.Prepare), and starts the run with that environment. It
// answers wire.Started: the run to watch, the lines to say first, each
// with its stream, and the session to attach to once the run completes.
// With nothing to add (NoRun) there is no run, and the lines are all. A
// parked add of the same new name is the error; one that runs is busy; one
// interrupted is resumed, as a start resumes the holder of its task
// (runner.Meet), and the add is told the task is busy. A holder of the
// task is met as the run starts. An add that names no repos takes the
// repo of the Wisp-Cwd folder. wispd checks the task's name, for add and
// rename. It makes these checks of the request's own words before it
// reads config.toml (add.Check, rename.Check), as wisp did: a config that
// won't load doesn't hide them, and their refusal says no config
// warnings.
//
// POST /v1/tasks/remove is wisp remove (wire.RemoveTask): with the config
// loaded for the request, it checks and plans the remove as the caller,
// in the Wisp-Cwd folder, its git and tmux reads with the request's
// environment (remove.Prepare), and starts the run with that
// environment. An unfinished run that holds the task is parked, the
// parked error, or busy, and wispd resumes one interrupted (runner.Meet).
// It answers wire.Started; for a remove that closes the window its
// caller runs in, InOwnSession, with the line that says the remove goes
// on in wispd last: the caller leaves without watching. Teardown runs in
// wispd with no terminal: no stdin, its output through the run's stream,
// and a cancel lets a running teardown finish before the undo.
//
// POST /v1/tasks/archive is wisp archive (wire.ArchiveTask) and POST
// /v1/tasks/rename is wisp rename (wire.RenameTask), each the same way:
// the config loaded for the request, the checks and plan as the caller in
// the Wisp-Cwd folder with the request's environment (archive.Prepare,
// rename.Prepare), and the run started with that environment; an
// unfinished run that holds the task is met as for a remove. An archive
// from inside the session it stops answers InOwnSession, with the line
// that says the archive goes on in wispd last; its stop switches every
// terminal on the session to another first. rename's hooks run in wispd
// with no terminal. Once either run completes, it says on stdout how to
// bring the task back.
//
// wisp migrate is a client of four endpoints, and moves one task per
// request, as it plans them. GET /v1/migrate is its plan, read as the
// caller, whose tmux pane says which task is its own (migrate.PlanMoves,
// wire.MigratePlan), with the config's warnings first. POST
// /v1/migrate/undo takes on each migrate run whose undo is under way,
// resumed unless it is under way already, and answers them
// (wire.MigrateDone.Undos) for wisp migrate to follow to their ends, and
// the tasks of those it couldn't resume (Stuck). POST /v1/migrate/run
// (wire.MigrateTask) starts one task's move (migrate.Prepare): a fresh
// run, or the one a migrate cut short, resumed; a check that fails
// before a run cut short that did something undoes that run first, and
// says what it said. A migrate run of the task under way, which this
// wispd has or a live process runs (another wisp migrate's, or one wispd
// resumed as it started), is never one cut short: the request follows it,
// answering Started.Following, also when it meets it only as it starts
// its own, and wisp migrate, once it ends, asks for the task again. The
// move of the caller's own task answers InOwnSession, with the line that
// says the migrate goes on in wispd last. POST /v1/migrate/trash moves
// the old trash into the trash, and pokes the purge chore when any moved.
// wispd executes one migrate run at a time (run.Workflow.OneAtATime): a
// start or resume that waits its turn answers Queued, with the line
// `wisp: waiting for wisp migrate`, and a cancel of a run still waiting
// that has done nothing ends it at once; one that has waits its turn to be
// undone. A run gives its turn back before its end goes to its watchers.
//
// POST /v1/tasks/resume is wisp resume (wire.ResumeTask), started as every
// task command is: the config loaded for the request, the checks and plan
// as the caller in the Wisp-Cwd folder (resume.Prepare), and the run
// started with the request's environment, its pivot its first activity, so
// a cancel finishes it. A run cut short that holds the task is finished
// first, once the start is in time (startTask's plan.Meet, meet): checked
// as task/resume on its task, resumed as its stored caller with its stored
// environment, whoever asks, the caller's secret-named variables added
// only when it is the run's own (the user of the user's run, an agent of a
// run an agent of its task started); a parked one is its *run.ParkedError,
// and one another process runs is busy. The answer is that run, Following
// and Again (Undoing when it was being undone), with the line `wisp:
// finishing the <workflow> of <task> that was cut short (run <id>)`, or
// `wisp: finishing the undo of the <workflow> of <task> first (run <id>)`,
// once wispd's execution has claimed it; the client follows it, then posts
// again, or ends with the run's own error when it parks or fails going
// forward. GET /v1/restore is wisp resume --all's plan (restore.PlanOf,
// wire.RestorePlan), the user's alone; the client posts each task in it
// with Restore set, one run each, and a task archived since, or whose
// session runs by now, has no run (NoRun). GET /v1/runs/{id} of a
// completed resume carries its result (wire.Resumed, run.Workflow.Result).
// wispd watches each agent a run resumed (claude.WatchResumed): one whose
// resume failed is marked failed and started fresh in its pane
// (agent.ResumeFailed); a watch asked for once wispd has begun to stop
// starts nothing (compose.Watches).
//
// GET /v1/prune?older-than=<days> is wisp prune's plan (prune.Plan,
// wire.PrunePlan): the worktrees with no session untouched for that long,
// and those whose worktree is gone, which anyone may read. wisp prune
// asks about each, and posts each answer as wisp archive or wisp remove
// would (POST /v1/tasks/archive, /v1/tasks/remove): a run of its own,
// checked as the caller. wispd never prunes on its own.
//
// POST /v1/import is wisp import (wire.Import), answered with wire.Said:
// checked as database/import (only you), it imports the old JSON records
// in Options.LegacyDir, or on a dry run says what it would, then adopts
// the worktrees under worktree_dir, read from the config loaded for the
// request, with no record, as archived. wispd imports them as it starts,
// so the request finds only those that came since.
//
// wisp about, wisp done and wisp title run no workflow: each asks one
// request and says the lines wispd answers (wire.Said), the config's
// warnings first for about and done, which also say them before a
// refusal (Error.Lines). POST /v1/tasks/about (wire.About) and POST
// /v1/tasks/done (wire.Done) name the task in the body (the caller's own
// when empty: its Wisp-Cwd folder, else its tmux session), read the
// config for the request, check task/set-about or task/done as the
// caller, and record the change and its event. POST /v1/agents/title
// (wire.Title) asks the name of the conversation of the open agent in
// the pane the edge decided is the caller's, from you or an agent; it
// names no pane itself.
//
// wispd is the only writer of a setup run; the process that runs its
// commands posts each moment (internal/api's setup.go). POST
// /v1/tasks/setup is wisp setup (wire.SetupTask), checked as task/setup:
// for each worktree with a setup, wispd begins a run and opens its setup
// window when the session runs, and otherwise answers a step the client
// runs in your terminal, holding the worktree's setup lock, after asking
// for its run (Here). wispd holds a mutex per worktree while it does,
// so a second wisp setup at once finds the first one's run running. A
// setup window still open on a failed run gets r typed into the pane that
// runs wisp _setup instead, out of copy mode first, and its process posts
// retry; wisp setup waits up to 2 s for that run to begin. A setup still
// running in its window is refused: setup is running there. The window's
// wisp _setup posts /v1/setup/{id}/started, which records the window's
// pane, which must be in the run's task's session, and the script, read
// from the config now, and sets the window working (a run that ended is a
// conflict); finished, which records the run's end (report.FinishSetup),
// the lockfiles' hashes, setup_finished, and setup.failed for a non-zero
// exit; retry, which begins the next run in
// the window, once the run ended and while it is the worktree's latest;
// and closed, which clears the window's status. Each is checked as
// task/setup on the run's task, and a run that's gone is a conflict. An
// end the process couldn't post comes spooled, a wisp envelope of event
// setup-finished, which the hooks applier records the same way as it
// drains the spool; posted live to /v1/hooks/wisp, which checks no
// caller, it is refused. GET /v1/setup?ref= is wisp setup --wait's read: where
// one worktree's setup stands, with its latest run's log
// (wire.SetupState), reading only it.
//
// Every task endpoint starts the same way (internal/api's startTask), its
// command's Prepare the only difference. It gives the config's warnings
// as its first lines, on stderr, then the lines its checks said, and on a
// refusal the same lines before its error (wire.Error.Lines), as a
// refused wisp rename --branch says the branch it keeps. Each answers
// within wire.StartWithin (Options.StartWithin in tests): checks that
// take longer start nothing, and say so, so a client, which waits
// longer (client.StartBudget), never leaves a run going it doesn't know
// of.
//
// POST /v1/router answers the hook router (wisp _hook) about one tool
// call: the call's task, and for each repo of the task the call is about,
// the hooks of its settings that take the call, why its settings can't be
// read, and on PreToolUse what its permission rules decide
// (domain-repo/permissions). A call outside any task is about no repo. It
// never decides who is calling: the router can't wait for ps and tmux. It
// stores nothing and never logs the call, whose input carries only its
// tool_name, tool_input and cwd; the router runs the hooks itself, and
// posts what they blocked to POST /v1/hooks/router.
package wispd
