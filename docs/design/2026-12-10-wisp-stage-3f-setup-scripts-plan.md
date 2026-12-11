# wisp stage 3f: setup and teardown scripts — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give scripts the task's display id, and replace the ten lifecycle hook points with the design's `setup` and `teardown` scripts, keeping `after-worktree-rename` until the owner switches database names.

**Architecture:** Two changes, neither touching the database.
- `gateway/scripts` gains `WISP_TASK_DISPLAY_ID`.
- `domain-repo/config` gains a `teardown` list next to `setup`, and maps the old hook names onto it with a warning.
- `command/` runs teardown where `before-worktree-remove` ran, and drops the other eight hook calls.

**Tech Stack:** Go 1.25, BurntSushi/toml, tools/deplint.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`: "Setup: ports, setup and teardown", "Calls made for the build" item 6. Branch `arch/3f-setup-scripts` on top of `arch/3d-events-task`.

## Global Constraints

- The variable is `WISP_TASK_DISPLAY_ID`. Its value is the task's id as stored today (8 base32 characters, `tasks.id`), which becomes the display id in the schema split. `WISP_TASK_QID` waits for the `Qid` type (stage 3e task 4).
- `WISP_NAME`, `WISP_REPO`, `WISP_WORKTREE_PATH`, `WISP_SESSION_NAME`, `WISP_NUMBER` and `WISP_OLD_NAME` keep their meaning.
- Config keys: `teardown = [...]` sits beside `setup = [...]`, both at the top level (global) and in each `[repos."<url>"]`. Global commands run first, then the repo's, as with setup.
- `after-worktree-rename` keeps working under `[hooks]` and `[repos."<url>".hooks]`. It is the only hook name left.
- Old names still run, with one warning per name per load:
  - `before-worktree-remove` and `before-workspace-remove` run as teardown: `wisp: config: <old> is now teardown; move it to teardown = [...] in <path>`;
  - `after-workspace-rename` runs as `after-worktree-rename`, with today's "is now" warning;
  - every other old or unknown hook name: `wisp: config: hook <name> in <section> of <path> no longer runs; wisp runs only setup, teardown and after-worktree-rename`.
- Where both `teardown` and an old remove hook are set, both run, `teardown` first. Neither is dropped silently.
- Teardown runs where `before-worktree-remove` runs today: same folder, same environment, and a failure stops the remove as today.
- No schema change. No change to `~/.config/wisp` or the real state. Never signal processes you didn't start.

## Review Focus

1. The owner's config today has `[repos."<backend>".hooks] before-worktree-remove = [backend-remove.sh]` and `after-worktree-rename = [backend-rename.sh]`. After this change, removing a backend worktree still drops its database, and renaming still renames it.
2. A hook for one worktree never sees another task's `WISP_TASK_DISPLAY_ID` inherited from the environment wisp runs in.
3. Removing a task with two repos runs each repo's teardown once.
4. A teardown that fails stops the remove and leaves the worktree, as `before-worktree-remove` does today.
5. `wisp rename` still gives `after-worktree-rename` `WISP_OLD_NAME`.

---

### Task 23: WISP_TASK_DISPLAY_ID for every script

**Files:**
- Modify: `gateway/scripts/scripts.go` (`Env`, `worktreeVars`, `Vars`)
- Modify: `command/setup.go` (`setupEnv`), and every other place that builds a `scripts.Env` (grep `scripts.Env{`)
- Test: `gateway/scripts/scripts_test.go`, and one e2e assertion in the existing setup or remove e2e test that runs a real script

**Interfaces:**
- Produces: `scripts.Env.TaskDisplayID string`. `Vars()` adds `WISP_TASK_DISPLAY_ID=<id>` when it is not empty. `worktreeVars` lists it, so it is never inherited.

- [ ] **Step 1: Write the failing tests**
  - `TestVarsIncludeTaskDisplayID`: `Env{..., TaskDisplayID: "3qmlt4wf"}.Vars()` contains `WISP_TASK_DISPLAY_ID=3qmlt4wf`; an empty one adds nothing.
  - `TestInheritedDropsTaskDisplayID`: with `WISP_TASK_DISPLAY_ID=other` in the environment, a command built for a worktree whose `TaskDisplayID` is `3qmlt4wf` sees only `3qmlt4wf`, and one with an empty `TaskDisplayID` sees none.
  - In an existing e2e test where a setup command writes its environment to a file: the file contains `WISP_TASK_DISPLAY_ID=` followed by the task's id from the store.
- [ ] **Step 2: Run them and watch them fail** (`go test ./gateway/scripts ./command -run 'TaskDisplayID' -count=1`).
- [ ] **Step 3: Implement.** `setupEnv` sets `TaskDisplayID: w.TaskID`. Do the same wherever a `scripts.Env` is built for a worktree that belongs to a task.
- [ ] **Step 4: Run the tests, then the full suite, deplint, lint.**
- [ ] **Step 5: Commit** `scripts: pass the task's display id as WISP_TASK_DISPLAY_ID`.

### Task 24: setup and teardown replace the hook points

**Files:**
- Modify: `domain-repo/config/config.go` (`RepoConfig`, `Section`, `Decode`, the hook name tables, a new `TeardownFor(repo string) []string` beside `SetupFor`)
- Modify: the legacy `config` package if it re-exports the section's fields
- Modify: `command/remove.go` (teardown in place of `before-worktree-remove`; drop `before-session-remove`, `after-session-remove`, `after-worktree-remove`), `command/task.go` (drop the four create and session hooks and `after-worktree-ready`), `command/restore.go` (drop `before-session-create` and `after-session-create`)
- Modify: `README.md` (the hooks section: setup, teardown, and `after-worktree-rename` until database names switch; the upgrade table)
- Test: `domain-repo/config/config_test.go`, `command/remove_e2e_test.go`

**Interfaces:**
- Consumes: Task 23's `Env`.
- Produces: `config.Section.Teardown []string`, `RepoConfig.Teardown []string`, `Section.TeardownFor(repo) []string`, which returns global then repo commands, then any old remove-hook commands mapped onto teardown (global then repo).

- [ ] **Step 1: Write the failing config tests**, one per constraint line above:
  - `teardown` global and per repo, in order;
  - `before-worktree-remove` alone maps onto teardown with the exact "move it to teardown" warning;
  - `before-workspace-remove` does the same;
  - both `teardown` and `before-worktree-remove` set: both run, `teardown` first;
  - `after-worktree-rename` still resolves with no warning;
  - `after-workspace-rename` maps with today's warning;
  - `after-worktree-create` (and an unknown name) gets the exact "no longer runs" warning and resolves nowhere.
- [ ] **Step 2: Write the failing e2e test** in `command/remove_e2e_test.go`. Use a sandbox config with only `[repos."<url>".hooks] before-worktree-remove = ["echo $WISP_TASK_DISPLAY_ID > <file>"]`. Removing the worktree writes the task's id to the file, and the command's stderr has the "move it to teardown" warning. Add a second case with `teardown = ["false"]`: the remove fails and the worktree is still there.
- [ ] **Step 3: Run them and watch them fail.**
- [ ] **Step 4: Implement.** Remove the dropped `runHooks` calls. Remove calls `scripts.Run(cfg.TeardownFor(repo), nil, dir, env)` where `before-worktree-remove` ran, or an equivalent that keeps "global, then repo". Keep `runHooks` only for `after-worktree-rename`.
- [ ] **Step 5: Update `README.md`.** Show `teardown = ["./scripts/drop-db.sh"]` in the example, list what each script gets (`WISP_TASK_DISPLAY_ID` included), and add the new rows to the upgrade table.
- [ ] **Step 6: Run the full suite, deplint lint and diagram, and lint.** Then run a sandboxed `wisp list` with the owner's config shape copied into the sandbox's `~/.config/wisp/config.toml`, and check the warning prints once.
- [ ] **Step 7: Commit** `setup: teardown scripts replace the lifecycle hooks`.
