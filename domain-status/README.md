# domain-status

What needs you.

Derives each agent's status from its turns and from setup failures, and decides when to notify you.
Owns the `status` and `status_history` tables: each agent's status, reason, since and seen, the ranking, the history of status changes (the target is 7 days; today `status_history` is kept 90 days, read by `wisp explain`), and `notify`.
A status belongs to an agent, or for a setup window, which has no agent, to its setup run. A pane shows its open agent's status, or a setup window its latest run's; a setup run records no pane, so the run is found through the pane id on its history rows. A fresh start in a pane is a new agent, with a fresh history.
`notify` waits 2 seconds after a change to needs you or done, drops it if a newer status or pane focus arrives, then raises `notification.requested`.
It does not deliver notifications and does not own turns or agents.

Pane registration lives in `domain-session/pane`. `status`'s readers (`Get`, `ByTmuxPane`, `Live`, `Placed`, `SessionPanes`, `Queue`) read the `pane` and `agent` tables by joins until the composer exists (stage 5). `claude.go` maps Claude hook events and Claude's own report to statuses. That becomes `domain-agent/turn` (turn events status consumes) and the Claude adapter.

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
