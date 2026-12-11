# wisp stage 3e: the schema split — Plan draft for the owner

> **Status: draft, not executed.** The other stage 3 slices only moved code. This one migrates `wisp.db`. The design says each such stage is merged and installed, with a backup first, before the next one starts. So it waits until PRs #11–#16 are merged and installed, and until the owner has read it.

**Goal:** Split today's `panes` and `tasks` rows into the tables the design gives each domain. Then move each domain's code onto its own tables with sqlc, codec, query, mutate and service files. No user-visible change, except where the design changes behaviour on purpose (status keyed to the agent).

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`: "Data model", "Inside a domain", "Ids", "Events". Earlier slices are the 3a–3d plans in this folder. The order follows the 3d final review's recommendation.

## Why it stopped here

Stages 3a–3d moved code into domain packages whole, and 3e-1 (PR on `arch/3e1-owners`) then moved the agent, conversation, resume and pane code to its owners. Rename and migrate now compose one transaction from session, agent and task. The cross-domain writes left (from the 3e-1 final review) are all fixed by changing the schema, so they come in this stage:

- **`panes`**:
  - `status.Set` writes `panes.agent`, the harness name, which belongs to agent;
  - `agent.Save` writes the conversation's columns, and `agent.Get`, `List` and `Info` read them;
  - `agent.List` reads status columns, kept until the composer joins them (stage 5);
  - `conversation.GetTitles` joins `tasks.about`.
- **`tasks`**:
  - `task.Create`, `CreateInTask`, `Rename` and `Migrate` write session columns (`tmux_name`, `stopped`);
  - `task.Delete` deletes the whole row, taking session, snapshot and port columns with it;
  - `runs.Begin` writes `tasks.number`, which belongs to ports;
  - `session` reads `tasks.folder`, and task's lookups read `tasks.number`.
- **`worktrees`**: every write is in `domain-task/task`.
- **`setup_runs`**: `task.Delete` deletes its rows.

Each step below has a migration, tested on a sandbox copy of the owner's real `wisp.db` as well as on fixtures, and needs a backup taken before it runs for real.

## Tasks, in order

1. **Agents, conversations and statuses.** Done on `arch/3e2-1-agents` (plan `2026-12-10-wisp-stage-3e2-1-agents-plan.md`). Migration 10 copies pane rows into `agent`, `conversation`, `status` and `status_history`. Migration 11 drops the moved `pane` columns and `status_events`, and records each setup run's window pane (`setup_run.pane_id`).
   - Add the `agents`, `conversations` and `statuses` tables. Each pane row with an agent becomes one agent with one conversation.
   - `agent.Save` stops writing conversation columns; `conversation` owns them.
   - The harness name moves from `status.Set` to agent.
   - `command/title.go` reads the goal through `domain-task` and passes it to `conversation`, which no longer joins `tasks`.
   - Status becomes keyed to the agent (`statuses`, `status_history`), as the design decided. History from before the split keeps its pane id and gets the agent id where the pane had one.
2. **Pane rows into the design's `panes` shape** (id, session_id, tmux_pane, window, created_at). Status's readers read through `pane`. Done with task 3, on `arch/3e2-2-sessions` (plan `2026-12-11-wisp-stage-3e2-2-sessions-plan.md`). Migration 12 copies sessions, snapshots, port blocks and pane ownership into their own tables. Migration 13 drops the moved `task` and `pane` columns.
3. **Sessions, snapshots and port blocks out of `tasks`.** Done, with task 2, in the same plan.
   - `task.Create`, `Rename`, `Migrate` and `Delete` stop touching session and port columns. The commands compose them as rename does now.
   - `runs.Begin` asks `ports` for the number.
   - The `domain-session` rules go back to `snapshot: [session]`.
4. **Worktrees into `domain-worktree/worktree`, and the task link into `domain-task/members`.** Done on `arch/3e2-3-worktrees` (plan `2026-12-11-wisp-stage-3e2-3-worktrees-plan.md`). Migration 14 adds `task_member`. Migration 15 drops `worktree.task_id`. `task.Delete` stops deleting `setup_runs`; remove composes `runs.DeleteFor(tx, worktreeID)`.
5. **`qid.Qid`, then sqlc.** Done, on `arch/3e2-4a-qids` (5a), `arch/3e2-4b-sqlc` and `arch/3e2-4c-sqlc-tables` (5b and 5c), all in plan `2026-12-11-wisp-stage-3e2-4-qids-sqlc-plan.md`. Every domain table's SQL runs through sqlc.
   - Add the `Qid` type and display ids beside it. 5a (qids, migration 16, `WISP_TASK_QID`) is done, on `arch/3e2-4a-qids` (plan `2026-12-11-wisp-stage-3e2-4-qids-sqlc-plan.md`); Existing 8-character ids become display ids; UUIDv7s are derived from `created_at`.
   - Then `WISP_TASK_QID`.
   - Run sqlc on `worktrees` first, then on each table as its task lands, with a CI check that generated code is current.

## Decided by the owner (2026-12-10)

- **Install between steps:** PRs #11–#18 are merged and installed first. Then 3e-2 lands one table at a time: one PR per task above, each migration also tested on a sandbox copy of the owner's real `wisp.db`, and each installed before the next starts.
- **Old status history:** each row gets the agent id where its pane had an agent, and keeps its pane id either way. Rows from panes without an agent stay keyed by pane.
