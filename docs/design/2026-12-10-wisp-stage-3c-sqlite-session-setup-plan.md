# wisp stage 3c: the database gateway, sessions and setup runs — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Move the database code into `gateway/sqlite`, so domain packages may use it. Then move the two smallest database-backed packages into their domains: `session/` into `domain-session/session` and `setup/` into `domain-setup/runs`. No behaviour change.

**Architecture:** Third slice of the design's stage 3, bottom up. Today every database-backed package imports the legacy `store`, which no domain may import. The design puts "opening the database, transactions, migrations, backups" in `gateway/sqlite`, so `store` moves there whole. After that, `session` and `setup` can move as they are. The one interface change: `setup` takes a `*task.Worktree`, and `task` is still legacy. So `runs` gets its own small input type, and callers convert.

**Tech Stack:** Go, `tools/deplint`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md` ("Gateways", "Domains and what each owns", "Setup: ports, setup and teardown"). Earlier slices: `2026-12-10-wisp-stage-3a-platform-plan.md`, `2026-12-10-wisp-stage-3b-repo-worktree-session-plan.md`.

## Global Constraints

- No behaviour change: every SQL statement, path, log file name, message and exit code stays byte-identical. Existing tests move with their code and keep their assertions.
- Domain packages import only what `.deplint.rules.yml` allows. In particular, no domain package may import a legacy unit (`store`, `task`, `config`, `event`, `command`, ...). Remove each legacy unit from the root rules when its package is deleted, and add the new packages to the legacy callers' allow lists.
- Callers import the moved packages directly; no alias packages are left behind.
- Sqlc, codecs and query/mutate/service files are **not** part of this slice; the moved code keeps its hand-written SQL.
- Run `go run ./tools/deplint lint` and `go run ./tools/deplint diagram`, and commit regenerated files with each task.
- Never run wisp against real state; tests use temp dirs.

## Review Focus

1. Opening an existing database with an older schema still migrates it, and one with a newer schema is still refused with today's message.
2. A damaged database is still reported with today's text, and `wisp db restore` still finds the latest backup.
3. A first `wisp setup` on a task still assigns the lowest free number, writes it to `tasks.number`, and passes it to the script as `WISP_NUMBER` in the same run.
4. A setup log still lands at `logs/setup-<repo>--<name>-<time>-<id>.log`.
5. A stopped session's snapshot is still saved only when it changed.

---

### Task 17: `gateway/sqlite` owns the database

**Files:** move `store/store.go`, `schema.go`, `backup.go`, `move.go` and their tests to `gateway/sqlite/` (package `sqlite`); update every importer (`command`, `event`, `pick`, `session`, `setup`, `status`, `task`; grep tests too); delete `store/`; remove the legacy `store` unit from the root rules.

- [ ] `git mv`, change the package clause, and requalify callers (`store.Open` becomes `sqlite.Open`, and so on). Where a caller file already has a local named `sqlite`, import as `wsqlite`. Don't rename any identifier.
- [ ] `gateway/*` may import only `common/*`. `store` imports only `common/timefmt` today, so no rule change is needed for the gateway itself.
- [ ] Tests pass unchanged; deplint lint and diagram; commit `sqlite: move the database into gateway/sqlite`.

### Task 18: `domain-session/session` owns what wisp keeps per tmux session

**Files:** move `session/session.go` (+ test) to `domain-session/session/`; update `command`; delete `session/`; remove the legacy `session` unit from the root rules.

- [ ] `session` uses `snapshot.Snapshot`, so inside `domain-session` the edge runs `session → snapshot`. Change `domain-session/.deplint.rules.yml` to `session: [snapshot]` and `snapshot: ['-']`, keeping `pane: [session]`.
- [ ] Replace the "will own" line in `domain-session/session/doc.go` with a present-tense one.
- [ ] Tests pass unchanged; deplint; commit `session: move session records into domain-session`.

### Task 19: `domain-setup/runs` owns setup runs

**Files:** move `setup/setup.go` (+ test) to `domain-setup/runs/` (package `runs`); update `command`; delete `setup/`; remove the legacy `setup` unit from the root rules.

**Interfaces:**
- `runs` must not import `task`. Add to `runs`:
  ```go
  // Target is the worktree a run is for.
  type Target struct {
      ID       string // the worktree's id
      TaskID   string
      Label    string // <repo>/<name>, as task.Worktree.Qualified()
      Path     string
      Number   int    // WISP_NUMBER; Begin fills it in
  }
  ```
  `Begin(st, t *Target)` and `Stale(st, t *Target)` take it in place of `*task.Worktree`, and use `t.Label` where they used `w.Qualified()`.
- Callers convert with one helper in `command`, `setupTarget(w *task.Worktree) *runs.Target`. After `Begin`, they copy `t.Number` back to `w.Number` wherever `w.Number` is read later, so `WISP_NUMBER` is unchanged. Grep each caller for reads of `w.Number` after `Begin`.

- [ ] Write a test in `command` first. It runs `Begin` on a task with no number and asserts that the worktree passed in ends up with the assigned number. Watch it fail to compile against the new signature, then make it pass.
- [ ] Replace the "will own" line in `domain-setup/runs/doc.go`.
- [ ] Full suite, deplint, golangci-lint (`GOOS=darwin`); commit `setup: move setup runs into domain-setup`.
