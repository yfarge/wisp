# How ports and databases are kept apart

Type: grilling
Status: resolved

## Question

How should two workspaces of the same app repo run side by side?

- A per-repo slot number for each workspace (`WS_SLOT`), stored in the state database.
- A port offset of 10 × slot.
- A `appdb_<name>` database cloned from a template database and dropped on remove.
- The two app changes that come first: an env-driven backend listen port and an env-driven frontend dev API URL.
- What to do about the shared workflow engine, queue, cache, search and login cookies.

Inputs: ticket 05.

## Answer

**Each workspace gets a number for life. Its ports and database are worked out from that number by per-repo scripts, and at most one backend runs background work at a time.**

**Priority:** a database per workspace first (it works today), then several frontends, then several backends (which need the app changes below).

**Numbers:**
- Every workspace has a **number** (`WS_NUMBER`), unique across all repos. It's given at the workspace's first setup (the lowest free number) and freed only by `ws remove`, per [When a workspace is stale](10-workspace-cleanup.md). A repo's main checkout counts as 0. The workspaces in a task share the task's number.
- It's called a *number*, not a *slot*, because the glossary already uses *slot* for what a workspace is.
- `ws` only passes `WS_NUMBER` to setup, the lifecycle hooks and the tmux session. Nothing about ports or databases is built into `ws`.

**Ports:** one block of 10 ports per workspace at `20000 + 10 × number`, with fixed offsets. Changed by [When a workspace is stale](10-workspace-cleanup.md); the first scheme, each service's base port + 10 × number, hit the shared dev containers' ports at number 60.

| Number | Backend API (+0) | Backend consumer (+1) | Vite (+2) | Storybook (+3) |
|---|---|---|---|---|
| 0 (main checkout) | today's port | today's port | today's port | today's port |
| 1 | 20010 | 20011 | 20012 | 20013 |
| 4 | 20040 | 20041 | 20042 | 20043 |

- Per-repo scripts in `~/.config/ws/scripts/` write the ports, the database name and an async-off setting into the worktree's untracked `mise.local.toml`. Shells and `mise exec` pick them up.
- A task's frontend finds its own backend at its block's +0.
- Nothing listened between 20000 and 44000 on 2026-12-07 (Linear is at 44450, macOS's temporary ports start at 49152), so numbers can go up to 2,399.

**Database:**
- Backend setup clones `appdb_<name>` from an idle `appdb_template` (`CREATE DATABASE … TEMPLATE`), then runs the branch's migrations.
- It sets both `DATABASE_NAME` and `DATABASE_URL`. Overriding only the URL would send some queries to `appdb` and others to the clone.
- Removing the workspace drops the database `WITH (FORCE)`. `ws rename` renames it.
- `appdb_template` is refreshed by hand with a script that clones `appdb` while it has no connections. Postgres won't clone a database that has any.
- A task shares one database, since only backend uses one.

**The worker:**
- The rule: **at most one worker across all workspaces**, normally the main checkout's. The worker is the half of a backend dev process that runs background jobs: the workflow worker and the queue consumers.
- In dev every worker polls every queue of the one shared workflow engine, so a job started in one workspace can otherwise run on another's code and database.
- The async-off default in each workspace means a plain `pnpm dev` there serves the API only. To work on a workflow or consumer, stop the main checkout's backend and start the workspace's with the worker on.
- `ws` doesn't check the rule, and never starts backends: they start only when you run `pnpm dev` or configure a window to.
- Accepted as shared: search indexes, the cache, and login cookies (`api.dev.app.example.com` on any port), so you log in again when you switch backends.

**App prerequisites, for the spec to list (no tickets filed):**
1. **Backend:** read the listen port from the environment (a literal port in `app.listen` on `main` at 2026-12-07), and have `dev` free only that port.
2. **Frontend:** read the dev API and WebSocket URLs from the environment (still pinned to the main API port on `main` at 2026-12-06).
3. **Backend tests:** stop the test script from sourcing `.env.test` over database settings that are already exported.

**Out of scope:** a Docker stack or hostname per workspace. The stack needs 8 GB or more and pins container names.

**Glossary:** **Number** added.

**Research:** [Worktree port and database isolation](../../../research/2026-12-05-worktree-port-and-database-isolation.md).
