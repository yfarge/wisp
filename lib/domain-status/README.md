# domain-status

What needs you.

Derives each agent's status from its turns and from setup failures, and decides when to notify you.
Owns the `status` and `status_history` tables: each agent's status, reason, since and seen, the ranking, the history of status changes (the target is 7 days; today `status_history` is kept 90 days, read by `wisp explain`), and `notify`.
A status belongs to an agent, or for a setup window, which has no agent, to its setup run. A pane shows its open agent's status, or a setup window its latest run's: the newest run recorded in its pane (`setup_run.pane_id`, which `domain-setup` writes as the window starts each run). A new setup run clears the statuses of its worktree's earlier runs. A fresh start in a pane is a new agent, with a fresh history.
`notify` waits 2 seconds after a change to needs you or done, drops it if a newer status or pane focus arrives, then raises `notification.requested`.
It does not deliver notifications and does not own turns or agents.

Pane registration lives in `domain-session/pane`. `status`'s readers (`Get`, `ByTmuxPane`, `Live`, `Placed`, `SessionPanes`, `Queue`) read the `pane`, `agent` and `setup_run` tables by joins until the composer exists (stage 5).
Its statements are in `status/queries.sql`, run through sqlc; `status/` also holds `internal/db` (generated, never edited) and `codec.go` (rows to values and back). Ids are typed: `agent.ID` and `pane.ID`, and a session's qid; a setup run's id stays an integer. A pane's latest agent is found by a copy of `domain-agent`'s subquery, which a test there keeps the same as agent's own. A setup window's latest run is its highest id, for the status it shows and for its history alike. `claude.go` maps Claude hook events and Claude's own report to statuses. That becomes `domain-agent/turn` (turn events status consumes) and the Claude adapter.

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
