# domain-agent/turn

An agent's turns, as events, and the hook inbox.

## Turns

`turn.started` is recorded when you send an agent a message (Claude's `UserPromptSubmit`), and `turn.ended` when it stops (`Stop`). wispd's hook applier records them with `Record`, in the transaction that applies the hook, as of the hook's time. Each has a `Turn` payload (`agent_id`, `pane_id`, `session_id`) and is partitioned by the agent. Nothing consumes them yet: the applier still sets the status itself (`status.Map`).

They are an agent's activity, which wispd's events chore deletes once they are a week old and every consumer wispd runs has passed them (Decision 24).

## The hook inbox

`hook_inbox` holds the id of each hook envelope wispd has applied, its harness and when. `Claim` puts an id in with what the envelope changed, in one transaction, and reports whether it was new: a hook that posted and was also spooled, or a spool replayed twice, applies once. `Applied` reads it.

The inbox keeps an id for `InboxKeep`, a week. wispd drops an envelope older than that unapplied, since it can't be told from a copy already applied, so the events chore deletes the ids older than that (`Forget`). It also deletes the `tool_call` rows that ended or timed out more than `CallsKeep`, a day, before (`ForgetCalls`); a call with no end stays. wispd stamps each id with when it applied, or with the envelope's own time when that is later (a clock ahead of wispd's); it ages an envelope that sent no time by its id's time. So every copy of an envelope whose id is forgotten is old enough to be dropped.

## Calls in flight

`tool_call` holds each agent's calls in flight, of every tool, which tell a command you typed with `!` in Claude from the agent's own (Decision 37): Claude fires `PreToolUse` for every call the agent makes, and nothing for a `!` command. wispd's hook applier keeps them:

- **Begin.** A `PreToolUse` of any tool, from the router (`wisp _hook`), posted to `POST /v1/router` or spooled, begins a call for the agent open in the router's pane, with its subagent and its fingerprint (`claude.Fingerprint`: its tool and input, hashed; the input isn't kept). It is in flight for `HookAllowance` (the 30 minutes Claude gives the router, since the command waits on the PreToolUse hooks) and its own timeout, or `DefaultTimeout`, ten minutes, when it gives none. `until` is that end, stored as `sqlite.Stamp` writes times. A spooled copy changes nothing.
- **End.** Its `PostToolUse` or `PostToolUseFailure` ends it, by its `tool_use_id`, an interrupted one's included (`End`). `Stop` ends the conversation's calls that began by then (`Stopped`), and so does a `SessionEnd` for `/clear` or `/resume`.
- **Background.** A background call (`claude.Background`: `run_in_background`, a `Monitor`, or a `PostToolUse` whose result names a background task, as Ctrl+B's does) keeps its mark (no `until`) through its `PostToolUse` and `Stop`, until the agent ends: Claude quits (`SessionEnd`, or the check finds it gone), and its calls are forgotten (`Quit`). A background `PostToolUse` sets the mark even when its `PreToolUse` went unheard.
- **Subagents.** A subagent's call (Claude's `agent_id` set) outlives `Stop`, since a background subagent runs on after its turn: only its own end, its timeout or the agent's end ends it.
- **Approval.** A `PermissionRequest` approves the one unapproved call in flight of the conversation and subagent whose fingerprint it matches (`Approve`). Claude's names no `tool_use_id`, so two calls with the same tool and input, or none, approve nothing. Approved means a `PermissionRequest` fired, not that you said yes: a denied call counts too. In `bypassPermissions` and auto mode none fires, so calls stay unapproved while in flight.
- **Unsure.** When wispd may have missed a call (it starts, `UnsureAll`; the router failed on a `PreToolUse`, `Unsure`; or it can't tie a router `PreToolUse` to an agent, because tmux can't read its pane, a spooled one names no pane or one whose tag changed, or its failure names no agent, `UnsureAll`), it adds a mark with no session: a call in flight no prompt approves, which `Stop`, or its timeout, ends.
- **Restarts.** A `SessionStart` of a Claude that started, or resumed a conversation, forgets the agent's ended calls and keeps any still in flight as background ones (`Restarted`): that Claude may load another folder's settings, with no router, so what wispd heard before tells nothing of it.

`CallsInFlight` is what `caller.Decide` reads: `Seen` (a call heard since the last restart), `Calls` in flight, `Approved` (every one matched a prompt; true for none), `Background`, and `Since`, when the latest call began or ended: a shell older than that is a call's. The events chore's `ForgetCalls` deletes the calls that ended over `CallsKeep` before, except each agent's latest end, and every call of an agent that ended. `DefaultTimeout` is Bash's longest; a `BASH_DEFAULT_TIMEOUT_MS` above it isn't read.
