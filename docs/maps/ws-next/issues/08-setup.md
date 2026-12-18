# How setup works

Type: grilling
Status: resolved

## Question

How should a new workspace's setup run so the session opens at once, failures are visible, and setup can be run again?

- **Where it runs.** A setup window, or a built-in `ws setup` that does a labelled run with `ws wait` returning the exit code, as Rex does.
- **Reporting.** Setup status in the workspace list, and a notification on failure.
- **Tools and commands.**
  - Running hooks under `mise exec`, so they use the worktree's tool versions.
  - Whether `mise trust` is still needed.
  - Adding `pnpm setup:precommit-hooks` to frontend setup.
- **Copying.** Whether cloning `node_modules` with `clonefile` or supporting `.worktreeinclude` earns a place.

Inputs: ticket 04.

- Tasks, from [Names, tasks and task folders](17-names-and-tasks.md): setup runs per workspace, including inside a task folder, and linking the hand-written parent config into a task folder is part of creating it.

## Answer

**Setup runs in a window of its own while the session is already open, reports through the status system, and can be run again.**

**Where it runs:**
- `ws add` creates the worktree and opens the session at once. The 20–44 s wait goes to zero.
- Setup runs as `ws setup` in a `setup` window. Each command gets a labelled heading, and output is logged under `~/.local/state/ws/logs/`.
- On success the window closes. On failure it stays open with the error and a key to retry.

**Config:**
- A `setup` key, per repo and global, separate from the nine lifecycle hooks, which stay blocking for quick steps. The import moves the current `after-worktree-create` commands into `setup`.
- A global `exec = "mise exec --"` setting goes in front of every setup command and lifecycle hook, run from the worktree, so each one uses the tool versions its branch pins. It fixes `pnpm install` running under the caller's Node. Because it's a setting, `ws` doesn't depend on mise.

**Commands:**

| Repo | `setup` |
|---|---|
| backend | `pnpm install`, `pnpm --filter @acme/backend run setup:cert` |
| frontend | `pnpm install`, `pnpm setup:cert`, `pnpm setup:precommit-hooks` (fixes the pre-commit hook that silently never runs in frontend worktrees) |
| tools | `mise install`, `uv sync` |

`mise trust` is dropped from all three. Checked 2026-12-06: a new frontend worktree was reported trusted with no `mise trust`, and `mise exec -- node --version` ran without a terminal.

**Windows:**
- A window can set `wait_for_setup = true` to start only once setup succeeds. This is for dev servers and test watchers.
- Claude and the editor start at once. Backend's Claude hooks use the global `node` and `sg`, not the repo's `node_modules`, so its guardrails work before setup finishes.

**Reporting:**
- The setup pane uses the status system from [How session status works](07-session-status.md): *working* while it runs, then *needs you* (reason: setup failed) with a notification on failure, cleared on success.
- The workspace list shows the last run's result and how long it took.

**Running it again:**
- `ws setup [name]` runs setup again in the setup window.
- `ws resume` reruns setup automatically when the last run failed or never finished. That repairs the four workspaces found with neither `node_modules` nor a cert.
- The list flags setup as **stale** when the repo's lockfiles (`pnpm-lock.yaml`, `uv.lock`) have changed since the last successful setup. A branch switch never reruns setup on its own.

**Not built:** whole-directory `clonefile` of `node_modules`, which saves only 5–9 s now that setup doesn't block and is discouraged by Apple, and `.worktreeinclude`, since nothing needs copying today.

**Tasks:** `ws add split-billing --repos backend,frontend` creates each worktree in the task folder, links the hand-written parent config in, and opens the one task session with a setup window per repo (`setup:backend`, `setup:frontend`) running in parallel.

**Glossary:** **Status** now covers any program in a pane, and *needs you* includes a failed setup. **Setup** now runs alongside the session, can be run again, and can be *stale*.
