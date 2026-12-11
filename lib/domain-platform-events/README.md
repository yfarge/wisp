# domain-platform-events

The event log, in the usual event-log style.

Owns typed payloads, partition keys, and consumers with saved positions.
It does not define the domains' event types.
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
