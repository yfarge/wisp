# wisp stage 3d: the event wrappers and the task package — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Retire the legacy `event` wrapper package so callers use `domain-platform-events/log` directly, then move the legacy `task` package whole into `domain-task/task`. No behaviour change.

**Architecture:** Fourth slice of the design's stage 3. Stage 3a left `event/` as aliases and wrappers over the moved event log. `task` imports it, so it goes first. Then `task/` (tasks and their worktree rows, lookup, rename, migrate and import) moves whole. Splitting `task.Worktree`'s rows into `domain-worktree/worktree` and the task link into `domain-task/members` comes with sqlc and the composer. That needs the schema work, which is not in this slice.

**Tech Stack:** Go, `tools/deplint`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md` ("Domains and what each owns", "Events"). Earlier slices: 3a, 3b and 3c plans in this folder.

## Global Constraints

- No behaviour change. Every SQL statement, event row, path, message and exit code stays byte-identical. Existing tests move with their code and keep their assertions.
- Domain packages import only what `.deplint.rules.yml` allows, tests included. No domain package may import a legacy unit (`command`, `config`, `pick`, `status`, ...). Remove each legacy unit from the root rules when its package is deleted. Add the new packages to the legacy callers' allow lists.
- Callers import the moved packages directly. No alias packages are left behind.
- No sqlc, codecs or schema changes in this slice.
- Run `go run ./tools/deplint lint` and `go run ./tools/deplint diagram`, and commit the regenerated files with each task.
- Never run wisp against real state. Tests use temp dirs.

## Review Focus

1. `wisp explain` (status history) and the event log behind `wisp info`'s recent events still show the same rows.
2. A refused or failed rename records no `task.renamed`. Today the event is recorded after the rename commits, and only a successful rename reaches it.
3. `wisp migrate` still records one `migrated` event per task.
4. `wisp add` to an existing task still finds the task by name and adds the worktree row in one transaction.
5. Importing old `ws` records (`wisp import`, and the automatic import when the store opens) still produces the same tasks and worktrees.

---

### Task 19b: ids come from `common/qid`

**Files:** move `NewID` from `gateway/sqlite/store.go` (and its test) to `common/qid` (the 8 base32 characters the spec calls the display id); repoint every caller (`task`, `domain-setup/runs`, `command`, tests); delete the unused `sqlite.TimeFormat`. `Stamp` and `Now` stay for now.

- [ ] Same output for every call: the function body moves unchanged. Full suite; deplint; commit `qid: ids come from common/qid`.

### Task 20: callers use the event log directly

**Files:** every importer of `wisp/event` (`command`, `task`, tests included). Delete `event/`. Remove the legacy `event` unit from the root rules.

**Interfaces:** the wrappers map one to one:
- `event.Event`, `event.Execer` and the kind constants become `eventlog.Event`, `eventlog.Execer` and `eventlog.<Kind>`. Import `wisp/domain-platform-events/log` as `eventlog`.
- `event.Actor`, `event.User` and `event.Agent` become `actor.Actor`, `actor.User` and `actor.Agent` from `wisp/common/actor`.
- `event.Record(st, e)` becomes `eventlog.Record(st.DB, e)`, `event.RecordIn(db, e)` becomes `eventlog.Record(db, e)`, and `event.Find(st, …)` becomes `eventlog.Find(st.DB, …)`.

- [ ] Move `event/event_test.go`'s real-schema test, which opens a database through `sqlite.Open`, into `domain-platform-events/log`. Its only dependencies are `gateway/sqlite` and std, both allowed. Keep its assertions.
- [ ] Full suite; deplint; commit `event: callers use domain-platform-events directly`.

### Task 21: `domain-task/task` owns tasks

**Files:** move every file in `task/` (`task.go`, `lookup.go`, `rename.go`, `migrate.go`, `import.go` and tests) to `domain-task/task/`. Update `command`, `pick`, and `status`'s tests. Delete `task/`. Remove the legacy `task` unit from the root rules.

- [ ] `domain-task` may import `domain-session` (for `snapshot`), `domain-platform-events` and `gateway/sqlite`, so the code needs no change beyond import paths. If deplint flags anything else, stop and report it instead of widening a domain rule.
- [ ] `status` is legacy, and its tests import `task`. Change those imports to the new path and add `domain-task` to the legacy `status` unit's list.
- [ ] Replace `domain-task/task/doc.go`'s "will own" line with a present-tense one. Say that the worktree rows in `Worktree` move to `domain-worktree` with sqlc.
- [ ] Full suite, deplint, golangci-lint (`GOOS=darwin`); commit `task: move tasks into domain-task`.

### Task 22: `domain-status/status` holds today's status package

**Files:** move `status/status.go`, `status/claude.go` and their tests to `domain-status/status/`. Update `command` and `pick`. Delete `status/`. Remove the legacy `status` unit from the root rules.

- [ ] `status` imports `gateway/claude`, `gateway/sqlite`, and (in tests) `task`, which is now `domain-task/task`. `domain-status` may import all three, so nothing changes beyond import paths.
- [ ] Today's `status` also holds pane registration, agent info, conversation titles and resume records, all as columns of `panes`. They move whole now. They split into `domain-session/pane`, `domain-agent/agent` and `domain-agent/conversation` with the schema split that keys status to the agent. Say so in `domain-status/status/doc.go` and `domain-status/README.md`.
- [ ] Full suite, deplint, golangci-lint (`GOOS=darwin`). Commit `status: move today's status package into domain-status`.
