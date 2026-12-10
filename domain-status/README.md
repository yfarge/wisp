# domain-status

What needs you.

Derives each agent's status from its turns and from setup failures, and decides when to notify you.
Owns each agent's status, reason, since and seen, the ranking, the history of status changes (the target is 7 days; today `status_events` is kept 90 days, read by `wisp explain`), and `notify`.
`notify` waits 2 seconds after a change to needs you or done, drops it if a newer status or pane focus arrives, then raises `notification.requested`.
It does not deliver notifications and does not own turns or agents.

Today `status` still holds pane registration, agent info, conversation titles and resume records, all as columns of `panes`. They move to `domain-session/pane`, `domain-agent/agent` and `domain-agent/conversation` with the schema split that keys status to the agent. `claude.go` maps Claude hook events and Claude's own report to statuses. That becomes `domain-agent/turn` (turn events status consumes) and the Claude adapter; `PaneOf` goes to `domain-session/pane`.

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
