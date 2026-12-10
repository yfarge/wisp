# domain-platform-events

The event log, in the usual event-log style.

Owns typed payloads, partition keys, and consumers with saved positions.
It does not define the domains' event types.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  consumer --> log
  log
  end
```
