# wisp stage 3e-1: code to its owner, before the schema split — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Move each function that reads or writes another domain's columns into the domain that owns those columns, so the schema split (3e-2) changes one package per table.

**Architecture:**
- Today's tables stay as they are, and every SQL statement stays the same, as a string.
- Agent, conversation and resume code moves from `domain-status/status` to `domain-agent`.
- Pane registration moves to `domain-session/pane`.
- `task.Rename` and `task.Migrate` stop writing `tasks.snapshot` and `panes.resume_cwd`. Their caller composes one transaction from the owning domains.

**Tech Stack:** Go 1.25, `database/sql` with modernc SQLite, tools/deplint.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`: "Domains and what each owns" and "Data model" (which table each folder owns). The 3e draft is `2026-12-10-wisp-stage-3e-schema-split-plan.md`; this plan is its tasks 1 and 2 without the schema change. Branch `arch/3e1-owners` on top of `arch/3f-setup-scripts`.

## Global Constraints

- No schema change and no change to any SQL statement's text. Behaviour is unchanged.
- Moves keep each function's body. The only renames are the ones listed in a task's Interfaces block, and every caller is updated directly, with no wrappers or aliases left behind.
- Domain imports go down the layers only: status is above agent and task; agent and task are above session and setup; session is above repo. Sibling domains (agent and task, for example) never import each other.
- A function that has to share a transaction with another domain's write takes a `sqlite.Execer` (or whatever transaction interface `gateway/sqlite` already has; add a `Querier` there if a read is needed) instead of opening its own.
- Each moved package's `doc.go` and the domain README describe what it now holds, in the present tense.
- Never signal processes you didn't start. Test only in sandboxes.

## Review Focus

1. `wisp rename` and `wisp migrate` still move the snapshot's pane folders and each agent's resume folder in the same transaction as the worktree paths. A failure in any part leaves all of them as they were.
2. The picker's agent list (`pick/data.go`) and `wisp info`'s agents show the same rows as before.
3. `wisp title` still sets, checks and keeps conversation names as before.
4. Restore after tmux dies still resumes each agent in its recorded folder.
5. A pane registered by a hook before its status is first set still gets its status, and a status set for an unregistered pane still registers it.

---

### Task 25: agent and conversation records into domain-agent

**Files:**
- Create: `domain-agent/agent/records.go` (+ `records_test.go` from the moved tests), `domain-agent/conversation/conversation.go` (+ test)
- Modify: `domain-status/status/status.go` (remove the moved code), `domain-status/status/doc.go`, `domain-status/README.md`, `domain-agent/README.md`, both `doc.go` files
- Modify callers: `command/status.go`, `command/restore.go`, `command/info.go`, `command/title.go`, `pick/data.go`, and their tests

**Interfaces** (all keep today's bodies and take `paneID` as now):
- `domain-agent/agent`:
  - `AgentInfo` becomes `Info`, `SaveAgent` becomes `Save`, `GetAgent` becomes `Get`, `Agents` becomes `List`, and `AgentPane` becomes `Listed`.
  - `Resume`, `SetResume`, `HasResume`, `SetResumeCwd`, `ClearResume`, `DeclineResume`, `ResumeDeclined`, `MarkRestore`, `GetResume`, `Recorded` and `SessionResumes` keep their names. If a name clashes with `Record`, `Start` or `Dedupe` in `agent.go`, the moved one gets a `Resume` prefix instead.
- `domain-agent/conversation`: `NewConversation` becomes `New`. `SaveTranscript`, `Titles`, `GetTitles`, `TitleChecked`, `AskTitle` and `TitleSet` keep their names.
- If conversation needs `Info`, it imports `domain-agent/agent`, a folder rule inside the domain (`conversation: [agent]`).

- [ ] **Step 1:** Move the code and its tests with `git mv` where a whole file moves, or by cut and paste where part of one does. Update the callers. Moved tests must pass unchanged, apart from the package names.
- [ ] **Step 2:** Update the `domain-agent` folder rules. Run deplint and add only the edges it reports that the layer rules allow. `domain-status` must not need `domain-agent` for anything except reading.
- [ ] **Step 3:** Run `go test ./... -count=1`, deplint lint and diagram, and lint.
- [ ] **Step 4: Commit** `agent: agent, resume and conversation records move into domain-agent`.

### Task 26: pane registration into domain-session/pane

**Files:**
- Create: `domain-session/pane/pane.go` (+ test)
- Modify: `domain-status/status/status.go`, `domain-status/status/claude.go` (`PaneOf`), the docs, and callers in `command/status.go`, `command/restore.go`, and tests

**Interfaces:**
- `pane.Pane{ID, SessionID, TmuxPane, Window string}`.
- `pane.Register(st *sqlite.Store, p Pane) error`, which is today's `status.Register`.
- `pane.Insert(tx sqlite.Execer, p Pane) error`. This is the insert inside `status.Set`, which keeps calling it in its own transaction.
- `pane.Place(tx sqlite.Execer, id, tmuxPane, window string) error`. This is the place update inside `status.Set`.
- `pane.Forget(st, id) error`. This is the `tmux_pane = NULL` half of `status.Detach`, which keeps its status half and calls `pane.Forget`.
- `pane.Of(pid int, parents map[int]int, panePids map[int]string) string`, which is today's `status.PaneOf`.
- Status keeps its readers (`Get`, `ByTmuxPane`, `Live`, `Placed`, `SessionPanes`, `query`) and `status.Pane`, because they read status columns. Its doc says they move to read through `pane` in the schema split.
- `status.Register`'s callers pass a `pane.Pane`.

- [ ] **Step 1: Write the failing test** `TestSetRegistersAnUnknownPaneThroughPane`: `status.Set` for an unregistered pane, with a session id, creates the row. Then `pane.Register` on a registered pane keeps its window when given an empty window. Run it and watch it fail to compile.
- [ ] **Step 2:** Move the code, update the callers, and run the whole status and command tests.
- [ ] **Step 3:** Run the full suite, deplint lint and diagram, and lint.
- [ ] **Step 4: Commit** `pane: pane registration moves into domain-session/pane`.

### Task 27: rename and migrate compose one transaction from the owners

**Files:**
- Modify: `domain-task/task/rename.go`, `domain-task/task/migrate.go`, `domain-session/session/*.go` (snapshot persistence lives there since 3c), `domain-agent/agent/records.go`, `gateway/sqlite` (a transaction interface, if one is missing), `command/rename.go`, `command/migrate.go`, and tests

**Interfaces:**
- `task.Rename(tx sqlite.Tx, taskID, newName, newSession, oldFolder, newFolder string) error` updates only `worktrees` and `tasks.tmux_name` and `tasks.folder`. It no longer touches `tasks.snapshot` or `panes`. Writing `tmux_name` on the task row stays until sessions get their own table, and its doc says so.
- `task.Migrate(tx sqlite.Tx, taskID string, m Move, e eventlog.Event) error` follows the same rule.
- `session.MoveSnapshotDirs(tx sqlite.Tx, taskID string, move func(dir string, agent bool) string) error` rewrites `tasks.snapshot` with today's code. It passes `agent` as `migrate.go` works it out today.
- `agent.MoveResumeDirs(tx sqlite.Tx, taskID string, move func(cwd string, paneID string) string) error` rewrites `panes.resume_cwd` with today's code.
- `command/rename.go` and `command/migrate.go` begin the transaction, then call `task.Rename` (or `Migrate`), `session.MoveSnapshotDirs` and `agent.MoveResumeDirs`, record the event where they do today, and commit. The migrate event stays in that transaction.
- `sqlite.Tx` is whatever the transaction type is: `*sql.Tx`, or an interface with `Exec`, `Query` and `QueryRow`.

- [ ] **Step 1: Write the failing tests:**
  - `TestRenameMovesSnapshotAndResumeDirsInOneTransaction` (command e2e): a task with a snapshot pane folder and a resume folder under the task folder. After `wisp rename`, both point under the new folder.
  - `TestRenameRollsBackWhenAPartFails` (unit, in `command`, or wherever the composition lives): make `agent.MoveResumeDirs` fail, for example with a resume row whose update is blocked by a trigger the test creates. Worktree paths, `tmux_name` and the snapshot stay as they were.
  - The same pair for migrate, if the existing migrate tests don't already cover the success case.

  Run them. The first should pass before the change (behaviour is unchanged); the second may need the new seam to exist.
- [ ] **Step 2:** Implement. `domain-task` must no longer import `domain-session/snapshot`; check with deplint after removing the edge from its rules.
- [ ] **Step 3:** Run the full suite, deplint lint and diagram, and lint.
- [ ] **Step 4: Commit** `task: rename and migrate leave other domains' columns to their owners`.
