# domain-status

What needs you.

Derives each agent's status from its turns and from setup failures, and decides when to notify you.
Owns the `status`, `status_history` and `pending_notification` tables: each agent's status, reason, since and seen, the ranking, the history of status changes (the target is 7 days; today `status_history` is kept 90 days, read by `wisp explain`), and the notifications waiting to be sent.
A change carries its time (`Change.At`, the hook's), which becomes the status's since: `status.Set` ignores a change older than the owner's last change, so a late hook never overwrites a newer status nor brings back one a None change cleared, and one of the same time applies in order of arrival. A change with no time is a local write, as of now, and always applies. Each change it applies is also a `status.changed` event (`status.ChangedPayload`: `pane_id`, `agent_id` or `setup_run_id`, `from`, `to`, `reason`, `source`, `notify`), partitioned by the agent's id, else the setup run's, and written in the change's transaction; its source is `Change.By` when the change names who made it. `status.SetIn`, `status.GetIn` and `notify.ScheduleIn` take the caller's transaction. `status.PaneChangedAfter` tells whether any status in a pane changed after a time, whoever held it, so a late hook in a pane whose agent moved away starts none there.
`report` applies what a harness reports about a pane, for wispd and for the CLI alike: `report.ApplyHook` applies a Claude hook in the caller's transaction, as of the hook's time, reading neither tmux nor ps (the pane, its tags and the agent's process come in), and `report.After` redraws the icon and reads the transcript once it commits. `report.ApplyPane` applies `wisp pane register`, `seen`, `status` and `set-resume` the same way, for wispd, as of the command's time. `report.Report` applies a status change (setup's window), and touches the task and schedules the note it owes in the same transaction. `report.PaneOf` reads a pane's tags as its pane's and task's ids and the task's name, never re-tagging; wispd's caller check, the CLI's and the hooks share it. `report.TitleAnswer` is `UserPromptSubmit`'s answer that names the conversation or reminds its agent to. `report.HeldBy` and `report.DeadTokens` judge agent tokens by their hash.
A status belongs to an agent, or for a setup window, which has no agent, to its setup run. A pane shows its open agent's status, or a setup window its latest run's: the newest run recorded in its pane (`setup_run.pane_id`, which `domain-setup` writes as the window starts each run). A new setup run clears the statuses of its worktree's earlier runs. A fresh start in a pane is a new agent, with a fresh history.
`notify` owns `pending_notification`. `Schedule` records a change to needs you or done as pending for 2 seconds (`notify.Delay`), keyed by its agent or setup run, and keeps a pending row whose since is newer. `Drop` deletes a pane's row when you look at the pane (`DropIn` in the caller's transaction). `Deliver` claims the rows due by now with one `DELETE … RETURNING`, so two wakers at once deliver each row once. It requests a note through `domain-platform-notification` for each row that is no more than 30 seconds late (`notify.Late`), whose pane's status still has the row's owner and since, and whose pane has a tmux pane you aren't looking at. A newer status drops a row by that comparison, not by a write. `Mood` picks the note's face. Its statements are in `notify/queries.sql`, run through sqlc, with `notify/internal/db` and `notify/codec.go` as in `status/`.
It does not deliver notifications and does not own turns or agents.

The urgency order is `status`'s: `status.Rank` places a status (needs you, done, working, idle, none), and `status.Before` orders two statuses with their since (the more urgent first; for two of the same, the longest waiting first for needs you, the most recent first otherwise). `MostUrgent`, `Queue`, `WindowIcon` and the composer (through `Assemble`) call them.
Pane registration lives in `domain-session/pane`. `status`'s readers (`Get`, `ByTmuxPane`, `Live`, `Placed`, `SessionPanes`, `Queue`) read the `pane`, `agent` and `setup_run` tables by joins until stage 7: hooks read one pane at a time, and the status line isn't an Item. `notify` reads a pane's open agent and conversation through `domain-agent` until stage 7 too: it notifies of one pane at a time. Each pane carries its latest agent's id (`Pane.AgentID`, empty for a setup window).
What it offers the composer (`domain-orchestration/view`): `Reporting`, the batched read of the placed panes that have a status, in the composer's transaction, each with its latest agent's id; and `Before`, `MostUrgent` and `Rank`, which `view.Assemble` calls to order an Item's agents and set its attention. `Reporting` keeps its joins until stage 7.
Its statements are in `status/queries.sql`, run through sqlc; `status/` also holds `internal/db` (generated, never edited) and `codec.go` (rows to values and back). Ids are typed: `agent.ID` and `pane.ID`, and a session's qid; a setup run's id stays an integer. A pane's latest agent is found by a copy of `domain-agent`'s subquery, which a test there keeps the same as agent's own. A setup window's latest run is its highest id, for the status it shows and for its history alike. `claude.go` maps Claude hook events and Claude's own report to statuses. That becomes `domain-agent/turn` (turn events status consumes) and the Claude adapter.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  history --> status
  notify --> status
  report --> notify
  report --> status
  status
  end
```
