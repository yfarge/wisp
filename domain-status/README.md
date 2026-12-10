# domain-status

What needs you.

Derives each agent's status from its turns and from setup failures, and decides when to notify you.
Owns each agent's status, reason, since and seen, the ranking, the history of status changes (the target is 7 days; today `status_events` is kept 90 days, read by `wisp explain`), and `notify`.
`notify` waits 2 seconds after a change to needs you or done, drops it if a newer status or pane focus arrives, then raises `notification.requested`.
It does not deliver notifications and does not own turns or agents.

Pane registration lives in `domain-session/pane`. Today `status` still reads pane rows (`Get`, `ByTmuxPane`, `Live`, `Placed`, `SessionPanes`) because they share the `panes` table; they move to read through `pane` with the schema split that keys status to the agent. `claude.go` maps Claude hook events and Claude's own report to statuses. That becomes `domain-agent/turn` (turn events status consumes) and the Claude adapter. `Set` also records the pane's harness name (`agent`), which moves to `domain-agent` with the split.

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
