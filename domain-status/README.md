# domain-status

What needs you.

Derives each agent's status from its turns and from setup failures, and decides when to notify you.
Owns each agent's status, reason, since and seen, the ranking, the history of status changes (kept 7 days, read by `wisp explain`), and `notify`.
`notify` waits 2 seconds after a change to needs you or done, drops it if a newer status or pane focus arrives, then raises `notification.requested`.
It does not deliver notifications and does not own turns or agents.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  history --> status
  notify --> status
  status
  end
```
