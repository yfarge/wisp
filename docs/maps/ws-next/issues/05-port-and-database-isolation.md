# How ports and databases are kept apart

Type: research
Status: resolved

## Question

How do the app's `backend` and `frontend` repos choose ports and local databases today, and how do other tools give each worktree its own?

- In the app repos: which ports the dev servers, cert setup and test runs use, how they're configured (env vars, config files, `mise`), and which local database or databases a dev run and a test run connect to.
- What breaks when two worktrees of the same repo run at once.
- Isolation techniques other tools use: a port offset or block per worktree derived from a hash or index, env vars written into the worktree, a database or schema per worktree, a template database clone, or containers.
- Recommend the cheapest scheme that would let two worktrees of each repo run side by side, and say what `ws` would have to do to set it up and tear it down.

## Answer

Today nothing is isolated. The backend API binds a hard-coded port, the proxied consumer takes its port from env, and the Vite frontend uses a fixed port. Both repos' `pnpm dev` scripts SIGKILL whatever already holds their port. The frontend's dev API and WebSocket URLs are pinned to the main API port. Dev and test runs both use one Postgres database, `appdb`, in the shared dev containers. The workflow engine, queue, cache and search are shared too. So a second backend worktree kills the first, branch migrations leak into the other worktree's database, and async work can cross over. Cert setup uses no ports: certs are per hostname and can be copied between worktrees. Other tools give each worktree a port block, either by hash (worktrunk's `hash_port`) or by persisted slot (Conductor's 10-port `CONDUCTOR_PORT`, tokenbooks/wt's `slot*100`). They clone a database per worktree with `CREATE DATABASE … TEMPLATE` and drop it on removal. The cheapest scheme: `ws` allocates a per-repo slot (main checkout = 0), stores it in the workspace record, and exports `WS_SLOT` to hooks and, via `tmux new-session -e`, to the session. Per-repo hooks write an untracked `mise.local.toml` with ports offset by `10×slot` and `DATABASE_URL`/`_NAME` pointing at `appdb_<name>`. The `_NAME` override is needed because some connections are built from it. The hooks clone that database from an idle `appdb_template`, run the branch's migrations, and drop it `WITH (FORCE)` in `before-workspace-remove`. Second-slot backends run without `pnpm dev` and with async work off. The database half works today. The port half needs two one-line app changes: an env-driven backend listen port and an env-driven frontend dev API URL. [Research](../../../research/2026-12-05-worktree-port-and-database-isolation.md)
