# domain-platform-events

The event log, in the usual event-log style.

Owns typed payloads, partition keys, and consumers with saved positions.
It does not define the domains' event types.
The event envelope and consumers with saved positions come in stage 7b, with the daemon, so `event` is rebuilt once with every part of the envelope filled (Decision 31). Until then `log` is the only part in use, and `notification.requested` is a call into `domain-platform-notification`, not an event.
Each event names the workflow run it was written in (`event.run_id`; NULL outside a run). `log.WithRun` puts a run's id in a context, and `log.RecordIn` records an event in the caller's transaction with the run and the actor that context carries, so an activity's events commit with its checkpoint.
The `log/` folder runs its statements through sqlc: `queries.sql`, `internal/db` (generated, never edited) and `codec.go` (rows to values and back).

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  consumer --> log
  log
  end
```
