# domain-agent/turn

An agent's turns, as events, and the hook inbox.

## Turns

`turn.started` is recorded when you send an agent a message (Claude's `UserPromptSubmit`), and `turn.ended` when it stops (`Stop`). wispd's hook applier records them with `Record`, in the transaction that applies the hook, as of the hook's time. Each has a `Turn` payload (`agent_id`, `pane_id`, `session_id`) and is partitioned by the agent. Nothing consumes them yet: the applier still sets the status itself (`status.Map`).

They are an agent's activity, which wispd's events chore deletes once they are a week old and every consumer wispd runs has passed them (Decision 24).

## The hook inbox

`hook_inbox` holds the id of each hook envelope wispd has applied, its harness and when. `Claim` puts an id in with what the envelope changed, in one transaction, and reports whether it was new: a hook that posted and was also spooled, or a spool replayed twice, applies once. `Applied` reads it.

The inbox keeps an id for `InboxKeep`, a week. wispd drops an envelope older than that unapplied, since it can't be told from a copy already applied, so the events chore deletes the ids older than that (`Forget`). It also deletes the `tool_call` rows that ended or timed out more than `CallsKeep`, a day, before (`ForgetCalls`); a call with no end stays. wispd stamps each id with when it applied, or with the envelope's own time when that is later (a clock ahead of wispd's); it ages an envelope that sent no time by its id's time. So every copy of an envelope whose id is forgotten is old enough to be dropped.

## Calls in flight

`tool_call` holds each agent's Bash calls in flight, which tell a command you typed with `!` in Claude from the agent's own (Decision 37): Claude fires `PreToolUse` for every Bash call the agent makes, and nothing for a `!` command. wispd's hook applier keeps them:

- **Begin.** A Bash `PreToolUse`, from the router (`wisp _hook`), posted to `POST /v1/router` or spooled, begins a call for the agent open in the router's pane. It is in flight for `HookAllowance` (the 30 minutes Claude gives the router, since the command waits on the PreToolUse hooks) and its own timeout, or `DefaultTimeout`, ten minutes, when it gives none. `until` is that end, stored as `sqlite.Stamp` writes times. A spooled copy changes nothing.
- **End.** Its `PostToolUse` or `PostToolUseFailure` ends it, by its `tool_use_id`, an interrupted one's included (`End`). `Stop` ends the conversation's calls that began by then (`Stopped`), and so does a `SessionEnd` for `/clear` or `/resume`.
- **Background.** A call with `run_in_background` keeps its mark (no `until`) through its `PostToolUse` and `Stop`, until the agent ends: Claude quits (`SessionEnd`, or the check finds it gone), and its calls are forgotten (`Quit`).
- **Subagents.** A subagent's call (Claude's `agent_id` set) outlives `Stop`, since a background subagent runs on after its turn: only its own end, its timeout or the agent's end ends it.
- **Approval.** A `PermissionRequest` for a Bash call approves the conversation's one unapproved call in flight (`Approve`). Claude's names no `tool_use_id`, so with two unapproved calls in flight it approves neither.
- **Restarts.** A `SessionStart` of a Claude that started, or resumed a conversation, forgets the agent's ended calls and keeps any still in flight as background ones (`Restarted`): that Claude may load another folder's settings, with no router, so what wispd heard before tells nothing of it.

`CallsInFlight` is what `caller.Decide` reads: `Seen` (a call heard since the last restart), `Calls` in flight, `Approved` (every one had a prompt; true for none) and `Background`.
