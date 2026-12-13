# domain-platform-events

The event log, in the usual event-log style.

Owns typed payloads, partition keys, and consumers with saved positions.
It does not define the domains' event types.
Each `event` row is an envelope (migration 22): `id` (`log.ID`, `qid::event:<uuidv7>`), `seq`, `type`, `schema`, `partition_key`, `payload` (a JSON object), `produced_at` and `source` (JSON: `kind`, `agent_id`, `task_id`, `task`, `pane`, `run_id`, `request_id`, each left out when empty; `log.Source`). `seq` is the event's place in commit order: `log.Append` takes `MAX(seq) + 1` in its `BEGIN IMMEDIATE` transaction, so consumers keep their place by it. `log.After` reads the events past a place, in `seq` order, as `log.Envelope`s.
A type is written only once `log.Register` names it, with how its partition key comes from its payload. The 14 old kinds (`task_created`, `worktree_added`, …) keep their names and are partitioned by their task's id. `log.Record` still takes a `log.Event`: it writes the detail with `task`, `task_id` and `repo` added as the payload, and the actor and the run as the source. `log.Find` reads them back as it did before the envelope: the detail without those three keys (`hook_blocked` keeps `repo`, which its writer puts in its detail), and the actor's kind, task and pane.
Migration 22 converted each old row: its id became `seq`, and its `id` is `qid.FromSeq` of that and its time (an unparsable time uses the Unix epoch). A detail that wasn't a JSON object is kept as text under `"detail"`. The source names the agent open in the actor's pane at the time, when the actor was an agent.
`event_consumer` holds each consumer's place (`last_seq`, `last_event_id`) and its failure (`failing_since`, `error`). `consumer.Dispatcher`, which wispd runs, hands each `consumer.Consumer` the events after its place, in `seq` order, passing over the types it doesn't read. A `Handle` consumer handles each event in one `BEGIN IMMEDIATE` transaction with the move of its place, so its writes and its place commit or roll back together. A `Deliver` consumer works outside the store, with no transaction open, and its place moves after (at least once). A consumer first seen starts at the end of the log, so history isn't replayed into it; one that fails before it has a place starts there too. A failing consumer is tried again after 1 s, 5 s, then every 30 s, logs each new error once, and blocks only itself; `wisp doctor` lists it. wispd passes every 1 s, for the CLI's writes, and when its own writes wake it. It runs two consumers, `status/notify` (which schedules the note a `status.changed` owes) and `desktop` (which posts each `notification.requested`); their names are their places, pinned by a test, since a renamed consumer would start at the end.
An agent's activity (`status.changed`, `turn.started`, `turn.ended`, `notification.requested`) is pruned: once an hour wispd's events chore deletes those more than a week old that every consumer it runs has passed (`consumer.Passed` over `Dispatcher.Names`, then `log.Prune`). A row a renamed or dropped consumer left holds nothing back. Every other event is kept for good. `log.Prune` never deletes the newest event, so `seq` never goes back: the next event's is past every consumer's place.
Each event names the workflow run it was written in (the source's `run_id`; none outside a run). `log.WithRun` puts a run's id in a context, and `log.RecordIn` records an event in the caller's transaction with the run and the actor that context carries, so an activity's events commit with its checkpoint.
The `log/` and `consumer/` folders run their statements through sqlc: `queries.sql`, `internal/db` (generated, never edited) and, in `log/`, `codec.go` (rows to values and back).

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  consumer --> log
  log
  end
```
