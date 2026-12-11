# wisp stage 3b: repo, worktree and the snapshot/harness split — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Move the code that needs no database into its domains: repo identity into `domain-repo/repo`, worktree and trash into `domain-worktree`, and split today's `restore` package into `domain-session/snapshot` (what a session looked like, how each pane comes back) and `domain-agent/harness` (the Claude adapter: resume arguments and process recognition). No behaviour change.

**Architecture:** Second slice of the design's stage 3, bottom up. These packages don't touch `store`, so they can move whole: callers switch imports and the legacy package is deleted (no wrappers). Splitting `restore` is the one place a dependency has to turn around: `domain-session` sits below `domain-agent`, so the snapshot planner can't import the Claude adapter; the caller passes the adapter in.

**Tech Stack:** Go, `tools/deplint`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md` ("Domains and what each owns", "Agents and harnesses", "Inside a domain"). Earlier slice: `2026-12-10-wisp-stage-3a-platform-plan.md`.

## Global Constraints

- No behaviour change: every argv, path, message and exit code stays byte-identical. Existing tests move with their code and keep their assertions.
- Domain packages import only what `.deplint.rules.yml` allows; in particular nothing in `domain-session` may import `domain-agent`, and no domain package may import a legacy unit (`store`, `config`, `event`, `command`, ...). Remove each legacy unit from the root rules when its package is deleted; add the domain packages to the legacy callers' allow lists.
- Callers import the moved packages directly; no alias packages are left behind.
- Run `go run ./tools/deplint lint` and `go run ./tools/deplint diagram` and commit regenerated files with each task.
- Never run wisp against real state; tests use temp dirs.

## Review Focus

1. A pane running `claude --model opus --resume x` still comes back as `claude --resume <id> --model opus` after a tmux restart (the restore plan for a Claude pane is unchanged).
2. A pane running a shell, or a non-Claude command, still comes back as it does today.
3. A worktree removed with unsaved work still goes to the trash folder with today's name.
4. `wisp add` in a repo whose remote is `git@github.com:org/name.git` still names the repo `name`.
5. `wisp hook` still recognises a Claude process launched as `node …/claude` (the `IsClaude` rules).

---

### Task 14: `domain-repo/repo` owns repo identity

**Files:** move `config/remote.go`, `config/repo.go` and their tests to `domain-repo/repo/`; update callers; delete the moved files from `config/`.

- [ ] `git mv`, fix the package clause, update imports (`grep -rn 'config.NormalizeRemoteURL\|config.DetectRepoName'`).
- [ ] Tests pass unchanged; deplint lint and diagram; commit `repo: move repo identity into domain-repo`.

### Task 15: `domain-worktree` owns worktrees and the trash

**Files:** move `worktree/worktree.go`, `worktree/branch.go` (and tests) to `domain-worktree/worktree/`, `worktree/trash.go` (and test) to `domain-worktree/trash/`; update callers (`command`, `pick`); delete `worktree/`; remove the legacy `worktree` unit from the root rules.

- [ ] If `trash.go` uses anything from `worktree.go` (or the reverse), keep the dependency one-way (`trash` may import `worktree`, per a `trash: [worktree]` line in `domain-worktree/.deplint.rules.yml`), never both.
- [ ] Tests pass unchanged; deplint; commit `worktree: move worktrees and the trash into domain-worktree`.

### Task 16: split `restore` into `domain-session/snapshot` and `domain-agent/harness`

**Files:**
- Create: `domain-agent/harness/claude.go` (+ test): `ClaudeResume`, `WithoutResume`, `IsClaude`, `AgentArgs`, `UnderPrintRun`, the flag tables, `Proc` if the process walk needs it.
- Create: `domain-session/snapshot/snapshot.go` (+ test): `Snapshot`, `Window`, `Pane`, `Same`, `Record`, `Plan` and its kinds, `PlanPane`, `Dedupe`, `Order`, `LayoutSize`, `ForegroundCommand`, `Join`.
- Modify: callers (`command`, `session`); delete `restore/`; remove the legacy `restore` unit from the root rules.

**Interfaces:**
- `PlanPane` today calls `WithoutResume` (restore.go:201). `snapshot` must not import `harness`. Give `PlanPane` a parameter `fresh func(resume []string) []string` (the harness's "start a new conversation from this resume command"); callers pass `harness.WithoutResume`. If `ForegroundCommand` or `PlanPane` use `IsClaude` or `Proc`, do the same: a parameter, or move `Proc` to `domain-session/snapshot` and have `harness` import it (`domain-agent` may import `domain-session`).
- [ ] Move tests with the functions they test; a test that exercised `PlanPane` with Claude records passes `harness.WithoutResume` and keeps its assertions.
- [ ] Run `go run ./tools/deplint lint` and paste its clean output in the report; deplint is what stops `snapshot` importing `harness`.
- [ ] Full suite, deplint, golangci-lint (`GOOS=darwin`); commit `restore: split into session snapshots and the Claude harness`.
