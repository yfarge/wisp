# domain-agent/turn

An agent's turns, as events, and the hook inbox.

## Turns

`turn.started` is recorded when you send an agent a message (Claude's `UserPromptSubmit`), and `turn.ended` when it stops (`Stop`). wispd's hook applier records them with `Record`, in the transaction that applies the hook, as of the hook's time. Each has a `Turn` payload (`agent_id`, `pane_id`, `session_id`) and is partitioned by the agent. Nothing consumes them yet: the applier still sets the status itself (`status.Map`).

They are an agent's activity, which wispd's events chore deletes once they are a week old and every consumer wispd runs has passed them (Decision 24).

## The hook inbox

`hook_inbox` holds the id of each hook envelope wispd has applied, its harness and when. `Claim` puts an id in with what the envelope changed, in one transaction, and reports whether it was new: a hook that posted and was also spooled, or a spool replayed twice, applies once. `Applied` reads it.

The inbox keeps an id for `InboxKeep`, a week. wispd drops an envelope older than that unapplied, since it can't be told from a copy already applied, so the events chore deletes the ids older than that (`Forget`). It also deletes the `tool_call` rows that ended or timed out more than `CallsKeep`, a day, before (`ForgetCalls`); a call with no end stays. wispd stamps each id with when it applied, or with the envelope's own time when that is later (a clock ahead of wispd's); it ages an envelope that sent no time by its id's time. So every copy of an envelope whose id is forgotten is old enough to be dropped.
