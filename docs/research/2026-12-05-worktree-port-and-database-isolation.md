# How worktrees can get their own ports and databases

Researched 2026-12-05 for the ws-next plan, ticket 05, against two repos: a Node backend in a TypeScript monorepo and its Vite frontend. I read their main checkouts without fetching and ran three read-only checks: `docker ps`, `lsof` on listening ports, and a `pg_database` size query. I ran no servers and changed nothing. External claims cite primary docs or READMEs.

## Summary

Today there's no per-worktree isolation. Every port is a literal in code or a committed file. Both repos' `dev` scripts start by `SIGKILL`ing whatever holds their port. Dev and test runs both use one Postgres database, `appdb`, on `localhost:5432`, inside a shared Docker Compose stack of dev dependencies.

A second worktree's frontend can already run on another port. The backend can't, because its listen port is hard-coded. The frontend also always calls the backend at its fixed port. Two worktree backends would also share the workflow engine, message queue, cache and search, so async work started in one can run in the other.

Other tools solve the port half the same way. Each worktree gets a small block of ports, chosen either by hash (worktrunk's `hash_port`) or by a persisted slot (Conductor's 10-port `CONDUCTOR_PORT` block, tokenbooks/wt's `slot * 100`). The tool then writes the values into the worktree's environment. For the database, the usual answer is one database per worktree cloned with `CREATE DATABASE … TEMPLATE`, and dropped on removal.

**Recommendation, cheapest first:**

1. `ws` gives each workspace a **slot**: the lowest free integer per repo, starting at 1. The main checkout is slot 0. `ws` stores the slot in the workspace record and passes it as `WS_SLOT` to hooks and to the tmux session.
2. Per-repo hooks turn the slot into a 10-port offset and a database `appdb_<name>`. They write both into an untracked `mise.local.toml`, clone the database from an idle `appdb_template`, and run the branch's migrations.
3. On remove, a hook drops the database. Killing the tmux session frees the ports.

The database half works today with no app changes. The port half needs two small app changes, a `PORT`-style env var for the backend's listen port and for the frontend's dev API URL. Until those land, slot 1 can run a frontend against the main backend and run backend tests, but not a second backend dev server.

## The two repos today: ports

| Process | Port(s) | Configurable? |
|---|---|---|
| Backend API (HTTPS) | the API port | No. The port is a literal in the `app.listen` call. |
| Backend event consumer server | the consumer port | Yes, by env. Only listens when the async modules are loaded. |
| Backend `dev` script | kills the API port | n/a. It runs `lsof -ti:<port> \| xargs -r kill -9` first, so a second worktree's `pnpm dev` kills the first one's backend. |
| Frontend Vite dev server (HTTPS) | the Vite port | Yes, by CLI flag: `vite --port N --strictPort`. |
| Frontend `dev` script | kills the Vite port | The same kill as the backend's, then `vite`. |
| Frontend → backend URL | the API port | Partly. The HTTP URL can be switched in dev; the subscription (WebSocket) URL is always the API port off production. |
| Storybook | the Storybook port | Fixed in the script. |
| Shared Docker deps (one Compose project) | Postgres 5432, plus queue, cache, search, auth, workflow and analytics services | No. Fixed host ports, and several services pin `container_name`, so a second Compose project can't start next to the first. |

The backend reaches the deps at fixed `localhost` addresses from a committed `.env.development`, and its `dev` script refuses to start unless they are listening.

**Cert setup uses no ports.** Both repos' `setup:cert` run `mkcert` for their dev hostnames into a gitignored `.cert/`. Certs are bound to hostnames, not ports, so every worktree can use the same certs on any port. Copying `.cert/` from the main checkout is equivalent to re-running `mkcert`.

**CORS won't block another port.** In dev, the backend allows any origin.

## The two repos today: databases

- **One database for dev and test.** The committed `.env.development` and `.env.test` set the same target: `localhost:5432`, database `appdb`. The local Postgres is 16.8 in the Compose stack. It holds `appdb`, the workflow engine's databases, `postgres` and the templates. `appdb` had open connections when I checked.
- **The database name is also set separately.** The app reads a database URL, but also builds connections from separate user, host, port and name variables. **Overriding only the URL would send some queries to `appdb` and others to the clone.** Override the database name too.
- **Some scripts hard-code `appdb`**: the one that generates migrations, the integration-test boot script, and a few reset and psql helpers. The migration deploy command itself reads the URL from the environment.
- **Test runs load env by sourcing the file** (`set -a; . ./.env.test`). Sourcing overwrites anything already exported, so per-worktree env set before the run is lost. The overrides have to be re-exported after sourcing, or the test command wrapped.
- **Dev runs load env differently**, with Node's `--env-file`. Node's docs say: "If the same variable is defined in the environment and in the file, the value from the environment takes precedence" ([Node CLI, `--env-file`](https://nodejs.org/api/cli.html)). So shell env from mise or tmux wins.
- **The workflow engine shares the Postgres container**, but uses its own databases.

## What breaks with two worktrees of one repo

**Backend × 2:**
- **The API port.** The second `pnpm dev` SIGKILLs the first. Even started directly, `listen` fails with EADDRINUSE. The consumer port collides too if both run with async on.
- **Database.** Both use `appdb`. A branch that adds a migration changes the schema under the other worktree. Seeds and test data mix.
- **Workflows.** Off production, every workflow routes to one shared task queue, and in dev a backend polls every queue. Two backends with async on therefore poll the same queues, and the engine hands each task to whichever worker polls first. That a workflow started by worktree B can run on worktree A's code and database is my **inference from the routing code, not observed**.
- **Queue, cache, search.** One broker, one cache and one search node, with the same topic and consumer-group names. Two consumers in one group split partitions. Search indexes would mix documents from two databases. **Inferred, not checked at runtime.**
- **Cookies.** Both backends serve one API hostname. Per [RFC 6265 §8.5](https://www.rfc-editor.org/rfc/rfc6265#section-8.5), "Cookies do not provide isolation by port", so a login on one backend overwrites the session cookie of the other.

**Frontend × 2:**
- **The Vite port.** `pnpm dev` SIGKILLs the other frontend. `vite --port N --strictPort` avoids it. Without `strictPort`, Vite "will automatically try the next available port" ([Vite server options](https://vite.dev/config/server-options)), so a server can silently land on an unexpected port.
- **Backend pairing.** Every frontend talks to the main API port, and the backend-URL setting is shared across ports. A worktree frontend can't target a worktree backend without a code change, and the WebSocket URL is pinned to the main API port anyway.
- **Per-worktree state.** `.cert/` and generated API client files are gitignored and per worktree. These are setup costs, not collisions.
- **Storybook** collides on its fixed port.

**Tests.** Backend integration tests in two worktrees hit the same `appdb` database and the same search, cache and queue. Frontend Vitest has no shared resources. Two backend integration runs at once might be safe because tests seed their own data, but that's **unverified**. They conflict for sure if the branches have different migrations.

## How other tools do it

| Tool | Ports | Database | Teardown | Source |
|---|---|---|---|---|
| Conductor (GUI) | "allocates ten ports to each workspace: `CONDUCTOR_PORT` through `CONDUCTOR_PORT+9`". Exposed to setup and run scripts with `CONDUCTOR_WORKSPACE_NAME`, `CONDUCTOR_ROOT_PATH` and `CONDUCTOR_WORKSPACE_PATH`. How the base is chosen isn't documented. | Left to the setup script. Workspace name is suggested "to name generated resources". | Archive script "runs before Conductor archives a workspace", meant for things outside the directory such as a per-workspace database. | [conductor.build/docs/core/scripts](https://www.conductor.build/docs/core/scripts) |
| worktrunk (CLI) | Template filter `hash_port`: "Hash to port 10000-19999", e.g. `npm run dev -- --port {{ branch \| hash_port }}` in a `post-start` hook. | Documented recipe: `post-start` stores a container name and `('db-' ~ branch) \| hash_port`, then runs a per-worktree `postgres:16` container. `sanitize_db` filter for a "database-safe identifier with hash suffix". | `pre-remove` runs `docker stop`. | [worktrunk.dev/hook](https://worktrunk.dev/hook/), [worktrunk.dev/tips-patterns](https://worktrunk.dev/tips-patterns/) |
| tokenbooks/wt (CLI) | Slot-based: `slot * stride + defaultPort`, stride 100 by default. | `{baseName}_wt{slot}`, "Created via `CREATE DATABASE ... TEMPLATE` (fast filesystem copy, not dump/restore)". Copies `.env` files and patches in the slot's values. | Teardown not checked. | [github.com/tokenbooks/wt](https://github.com/tokenbooks/wt) |
| Open Food Facts (project docs) | "Slots are handed out from 1 to 19, and each one reserves seven ports". `COMPOSE_PROJECT_NAME` gets the slot id appended, so each worktree runs its own Compose stack. | Per-slot Compose stack, so Postgres moves too (5432 → 8281 for slot 1; formula inferred from examples). | Not checked. | [openfoodfacts dev docs](https://openfoodfacts.github.io/openfoodfacts-server/dev/how-to-run-several-worktrees/) |
| git-worktree-runner (gtr) | None. Hooks `postCreate`/`preRemove`/`postRemove` get `REPO_ROOT`, `WORKTREE_PATH` and `BRANCH`. | None. Copies ignored files via `gtr.copy.include` or `.worktreeinclude`. | `preRemove` aborts removal on failure. | [README](https://github.com/coderabbitai/git-worktree-runner), [configuration.md](https://github.com/coderabbitai/git-worktree-runner/blob/main/docs/configuration.md) |
| Codex app, Cursor worktrees | None documented. Setup scripts only. Cursor exposes `ROOT_WORKTREE_PATH` and its example runs `npm run db:migrate`. | None | None | [Codex local environments](https://developers.openai.com/codex/app/local-environments), [Cursor worktrees](https://cursor.com/docs/configuration/worktrees) |
| vibe-kanban, claude-squad, container-use | vibe-kanban's `PORT`/`BACKEND_PORT` (0 = auto) are for its own server. Per-workspace dev-server port isolation isn't documented. claude-squad has none. container-use gives each agent a container (repo now archived). | None documented | None | READMEs on GitHub |

### General techniques

- **Hash vs slot.** A hash (worktrunk) needs no state, but two names can land on the same port. A slot (tokenbooks/wt, Open Food Facts, effectively Conductor) never collides but needs a persisted registry. `ws` already keeps one JSON record per workspace, so a slot costs one field.
- **Port 0.** Node assigns "an arbitrary unused port" when `port` is 0 ([Node net](https://nodejs.org/api/net.html)). That doesn't help here, because the frontend and the TLS hostnames need known ports.
- **Putting env into the worktree:**
  - mise `[env]` with `_.file` loads dotenv files, and a missing file is skipped ([mise environments](https://mise.jdx.dev/environments/)).
  - `mise.local.toml` is for "Personal overrides. Keep it out of version control", and "Every local file overrides every shared file in the same directory" ([mise configuration](https://mise.jdx.dev/configuration.html)).
  - direnv's `dotenv_if_exists` is the equivalent ([direnv stdlib](https://direnv.net/man/direnv-stdlib.1.html)).
  - Next.js notes that `PORT` "cannot be set in `.env`" because the server boots first ([Next CLI](https://nextjs.org/docs/app/api-reference/cli/next)). In general, the port has to come from the shell env or a flag, not from an app-level dotenv.
- **Postgres template clone** ([CREATE DATABASE](https://www.postgresql.org/docs/current/sql-createdatabase.html)):
  - `CREATE DATABASE new TEMPLATE src`.
  - The catch: "no other sessions can be connected to the template database while it is being copied. `CREATE DATABASE` will fail if any other connection exists when it starts". So the source should be an idle template, not the live `appdb`, which had connections.
  - Since PG15 the default `STRATEGY` is `WAL_LOG`, which suits small templates. `FILE_COPY` forces checkpoints.
  - `createdb -T` is the CLI form.
  - Teardown is `DROP DATABASE IF EXISTS … WITH (FORCE)`. FORCE "attempt[s] to terminate all existing connections" ([DROP DATABASE](https://www.postgresql.org/docs/current/sql-dropdatabase.html)). That it was added in PG13 is from memory, not from that page, but local is 16.8 anyway.
- **Schema per worktree.** Possible because the app reads `?schema=` from the URL. But there's no schema-level template copy in Postgres, so it would need migrate plus seed every time. A database per worktree is simpler.
- **Containers per worktree** (Compose project per slot, as Open Food Facts does; worktrunk's DB recipe). This gives full isolation of the shared services. But the shared dev containers' Compose file pins `container_name` and fixed host ports, the stack is heavy (two services alone are capped at 8 GB), and a private registry login is needed. It isn't cheap here.

## Recommended scheme: two worktrees per repo

**Goal:** slot 0 is the main checkout and keeps today's defaults. Slots 1 and up get offset ports and their own database. Shared infra stays shared.

### Port block

Offset = `10 × slot`. A block of 10, like Conductor's, leaves room for later ports.

| | slot 0 | slot 1 | slot 2 |
|---|---|---|---|
| backend API | today's port | + 10 | + 20 |
| backend proxied consumer | today's port | + 10 | + 20 |
| frontend Vite | today's port | + 10 | + 20 |
| Storybook | today's port | + 10 | + 20 |

None of these overlap the shared dev containers' ports for slots 1–9.

### Database

`appdb_<workspace name>`, with `-` replaced by `_` and truncated to 63 bytes. Its schema comes with the clone.

### What `ws` must do (the same for every repo)

1. **On `ws add`, before any hook:** allocate the lowest free slot ≥ 1 among the repo's records, and save it in the workspace record.
2. **Expose it.** Add `WS_SLOT` (and, for convenience, `WS_PORT_BASE`, e.g. `10 × slot`) to the hook env next to `WS_NAME` (`hook/hook.go:45-48`). Also pass it to the tmux session with `tmux new-session -e WS_SLOT=… -e WS_NAME=…` (tmux 3.8 installed; `tmux/tmux.go:21` passes no env today), so window commands can use it too.
3. **On `ws remove`:** run the hooks as today. The slot is freed when the record is deleted.
4. **Optionally, `ws list`** shows the slot and ports, the way worktrunk's `[list] url` does.

### What the per-repo hooks do (a script each, in `~/.config/ws`)

**backend, `after-worktree-create`** (after `mise trust`):
1. Write `mise.local.toml` with:
   ```toml
   [env]
   PORT = "<API port + base>"   # needs the app change below
   CONSUMER_PORT = "<consumer port + base>"
   DATABASE_NAME = "appdb_<name>"
   DATABASE_URL = "postgresql://…@127.0.0.1:5432/appdb_<name>"
   ```
   Add `mise.local.toml` to `.git/info/exclude`. The backend's `.gitignore` doesn't ignore it.
2. Clone the database:
   ```sh
   psql -d postgres -c 'CREATE DATABASE "appdb_<name>" TEMPLATE appdb_template'
   ```
   `appdb_template` is an idle copy refreshed by hand when no backend is connected, e.g. `CREATE DATABASE appdb_template TEMPLATE appdb` with slot 0 stopped. Fallback if the template is missing: `pg_dump -Fc appdb | pg_restore -d appdb_<name>` (no exclusive-access requirement).
3. Run `mise exec -- pnpm run migrate` (whatever applies the branch's migrations) against the clone. Hooks run under `sh -c` without mise activation, hence `mise exec`.
4. Copy `.cert/` from the main checkout instead of re-running `mkcert`. Same files, since certs are per hostname.

**backend, `before-workspace-remove`:** run `psql -d postgres -c 'DROP DATABASE IF EXISTS "appdb_<name>" WITH (FORCE)'`. Use `before-…` so the hook can still read the worktree, or use `after-workspace-remove` with `WS_NAME`, since the name is derivable.

**frontend, `after-worktree-create`:** copy `.cert/`. Write `mise.local.toml` with `[env] WS_VITE_PORT = "<Vite port + base>"`, and launch with `pnpm exec vite --port $WS_VITE_PORT --strictPort`, never `pnpm dev`.

**Dev window commands in slot ≥ 1:**
- backend: start the server directly, not with `pnpm dev`, to avoid its port kill. Run it with async work off, so the worktree runs no workflow worker or queue consumers and doesn't steal the main backend's async work.
- Caveat (**unverified**): workflows started by a backend with async off still go to the shared workflow queue and run on slot 0's worker against `appdb`. So async features stay testable only in slot 0, until the app scopes workflow queues per instance.

**Tests in slot ≥ 1:** re-export `DATABASE_URL` and `DATABASE_NAME` after sourcing `.env.test`, or wrap the test command. The test scripts source the file and would otherwise point back at `appdb`. Generate migrations with the URL set by hand, not through the script that hard-codes `appdb`.

### App changes this depends on (small, outside `ws`)

1. Backend: listen on `process.env.PORT`, with today's port as the default. Without it, slot ≥ 1 can't run a backend dev server at all.
2. Frontend: read the dev API and subscription URLs from an env var with today's value as the default. Without it, every frontend talks to the main API port, which is fine when only the frontend changed.
3. Nice to have: the migration and test scripts respect an already-set `DATABASE_URL`. A per-instance workflow-queue prefix would isolate async work.

### What this doesn't isolate

The workflow engine, queue, cache, search, auth and analytics services stay shared. Cookies on the dev hostnames are shared across ports. Full isolation would mean a Compose project per slot after removing the pinned `container_name`s and parameterizing host ports. That's real work in the app's repo and costs several GB of RAM per slot, so it isn't worth it for "two worktrees side by side".
