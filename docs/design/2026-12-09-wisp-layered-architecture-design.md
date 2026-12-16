# wisp: layered architecture, domains and daemon

Status: draft for review (fourth draft of the domains), 2026-12-10
Repo: `yfarge/wisp` (Go)
Research behind each decision, in `docs/research/`:

- `2026-12-09-go-cli-layering.md`: how large Go CLIs are layered
- `2026-12-09-ddd-ports-adapters-in-go.md`: domain-driven design in Go
- `2026-12-09-wisp-domain-map.md`: wisp's concepts, tables, commands and I/O today
- `2026-12-10-read-composition-in-go.md`: building one view from several domains
- `2026-12-10-journals-for-resumable-flows.md`: journals for multi-step work
- `2026-12-10-daemon-and-clients.md`: a local daemon with thin clients
- `2026-12-10-caller-identity.md`: telling the user from an agent: tokens and peer credentials
- `2026-12-10-telling-users-from-agents.md`: whether that is standard practice

Terms used here:

- **Harness**: the program that runs an agent, such as Claude Code or omp. An **adapter** is wisp's code that talks to one harness.
- **Workflow**: the code behind one command that changes several domains (add, remove, ...), made of **activities**, Temporal's names. A **run** is one execution of a workflow. Unlike Temporal, nothing is replayed (see "Writing: workflows").
- **Pivot**: the activity in a workflow after which it can't be undone, only finished.
- **Port block**: a task's 10 ports, picked by a number wisp assigns at first setup.
- **Sub task**: a task an agent created from inside another task (its parent). An agent's **scope** is its own task and its sub tasks, and theirs.

## Why

wisp grew as a flat set of packages. Commands open SQLite, run tmux and git, and exit the process from deep inside helpers. That has caused real problems:

- **Two answers to one question.** `wisp list` and the picker both call `task.Dormant`, but each gathers its inputs differently (which commits count, how fresh they are, how "live" is found), so they can disagree about the same task.
- **Half-done work.** A command such as `add` or `migrate` that fails after git succeeded and before tmux did leaves a worktree no row knows about. `add` undoes by hand; `migrate` keeps three progress columns on the `task` row.
- **A daemon in pieces.** Detached `_notify` and `_cleanup` processes, the picker reloading every second, a status check every 5 seconds, every Claude hook running `ps -A` and several tmux lookups, and a daily backup triggered by whichever command runs first.
- **Agent rules that miss agents.** wisp treats a caller as an agent only when `CLAUDECODE=1` is set, so omp agents aren't held to the rules at all.

The goal is a layered structure (apps over lib, domain packages, a deplint rules file per package): small domains with clear ownership, layers that only call downward, no cycles, a README and generated dependency diagram per domain checked in CI, plus one long-running process that owns the state.

## Goals

- Every table, setting and rule has exactly one owner; only the owner reads or writes it.
- Functionality lives in the lowest domain where it fits. A lower domain never knows about a higher one; it may store a higher domain's id without interpreting it.
- The package graph has no cycles and only points down; CI fails otherwise, and fails if a domain's diagram is out of date.
- One composed view of a task, used by every UI, so two UIs can't disagree.
- Multi-step work survives a crash, an upgrade or a reboot, and resumes by itself.
- One daemon, started by launchd at login, owns the database, the workflows, notifications, cleanup, status checks and backups.
- Hooks never block or fail an agent, even when the daemon is down.
- The daemon decides who is calling; agents can never do more than they can today.
- New harnesses can be tried by writing one adapter.
- wisp keeps working after each stage of the move; each stage is one mergeable PR.

## Non-goals

- A pluggable multiplexer. wisp stays on tmux for good.
- An omp adapter now. The adapter layer exists; Claude is its only full adapter.
- GraphQL or any query language for the UI.
- Remote access (phone, web). The API shouldn't prevent it, but nothing is built for it.
- An ORM.
- Validating config more deeply than today.

## Anti-goals

The work fails, however clean the code, if:

- an agent can do anything outside the scope table in "Who is calling" (which you approved; it grants agents more over their sub tasks than today);
- a hook ever makes an agent wait noticeably or fail, or a hook event is lost when the daemon is down;
- an undo deletes work you made (for example a worktree with edits);
- a rule like "dormant" ends up implemented in two places again;
- a stage leaves wisp broken between PRs, or loses existing tasks, worktrees, agents, databases or history.

## Constraints

- macOS, Go, one SQLite database (WAL mode), tmux, Claude Code hooks, launchd.
- The existing database, tasks folders, tmux sessions and per-task Postgres databases must carry over through migrations; nothing is recreated by hand.
- Claude Code hooks have a tight time budget; `UserPromptSubmit` must stay synchronous because it returns the conversation name.
- CI's macOS runners are scarce; tests must stay runnable locally and reasonably fast.
- Conventions to follow where they fit: domain packages, codec / query / mutate / service, coordinators in orchestration, calls down and events up, central authorization policy, per-domain config folders, deplint rules and generated README diagrams.

## Approaches considered

| Question | Options | Chosen | Why |
|---|---|---|---|
| How data is accessed | Hand-written SQL in commands (today); layered domains with codec, query and mutate services | Layered domains | One owner per table; one way to read it |
| What runs the SQL | sqlc; an ORM (GORM, ent); hand-written `database/sql` | sqlc | Exact SQL the joins and SQLite need; typos fail at generate time; keeps the codec layer. GORM fails at runtime; ent would take over migrations. |
| How a UI gets a task's row | Each app reads each domain; a read-only "views" package; GraphQL-style field resolvers | One composer in orchestration (API composition) | Go has no field resolvers; one `Gather` plus a pure `Assemble` puts every derived field in one place |
| Interfaces to outside systems | A shared `ports` package; consumer-declared interfaces; concrete gateway types, one per system | Concrete gateways: one leaf folder per system, concrete types | One tmux, one git: no second implementation, so no interface |
| Interfaces to harnesses | Claude only, no interface; an adapter per harness | Adapters: one interface, one implementation per harness | You want to try other harnesses |
| How tests touch tmux and git | In-memory fakes with contract tests; the real thing in a sandbox | Real in a sandbox; a conformance suite only for harness adapters | Fakes grow into simulators; wisp's tests already run real tmux on a private socket |
| Partial failure in a command | Undo what's done; record progress and resume; Terraform-style forward only | Workflows whose runs are saved step by step, with the saga pivot: undo before it, finish after it | The standard saga pattern; Temporal-based systems do the same |
| Workflow engine | go-workflows or DBOS on SQLite; our own | Our own, about 500 lines | Both libraries assume a long-lived worker would take over another process's live run; they add 18 and 9 dependencies |
| Process model | CLI only (today); optional daemon; required daemon | Required, started by launchd at login | One writer, one place for workflows and timers, live picker |
| Environment for workflows | The daemon's own; the caller's, per request | The caller's for workflows; a fixed one for the daemon's own chores | What Gradle and Bazel do for user work |
| Who is calling | Trust an env var (today); peer process check; per-agent token | Token that can only restrict, plus a parent-process check; the caller records both you and the agent | Neither alone is enough; every agent-identity standard records both (RFC 8693's `sub` and `act`) |
| Agent rules | Each domain's own; one central policy; Cerbos itself | A central policy file shaped like Cerbos's, with a small checker; each domain checks before a change | A policy server's model without a second server; wisp has about ten rules |
| Where the caller lives | A `domain-access`; the caller in `common` | The caller in `common`: `Actor` in `common`, identified at the daemon's edge, carried in the context | No access domain: the caller's type in `common`, decided at the apps' edge, the policy checked in one place |
| What an agent may touch | Today's list of refusals; scope | Its own task and its sub tasks; it proposes removing its own task and you remove it | Limits damage to what the agent started |
| Notifications | A domain of their own; part of status; a platform primitive | Status decides, `domain-platform-notification` delivers, one consumer per channel | Like a platform package for outbound delivery; lets a phone channel join later |
| Platform | One `domain-platform` with folders; sibling packages | Five sibling `domain-platform-*` packages | Small siblings, none nested: each imports only what it needs |
| Lifecycle hooks | Ten generic hook points (today); per-repo setup scripts | `setup` and `teardown` scripts per repo | Only 2 of 10 hook points are used, both for the task's database |
| Per-task resource names | By task name (today); by task id | By task id | Renaming a task then renames nothing outside wisp |
| Config ownership | One central type; each domain owns its section | Each domain owns its section | Each domain owns and checks its own config |
| How to get there | In stages; a rewrite beside the old code | In stages | Something mergeable every PR |

## The design

### Layers

From top to bottom. A package may import any package below it, never above. Two domains in the same row of the graph never import each other.

1. **Apps**
   - `wispd`: the daemon, run as `wisp _daemon`. The only app that imports `domain-orchestration`, and the one that builds the gateways the domains use. It also runs the trash's purge, `wisp _purge`, as its child.
   - `cli`: the `wisp` commands. Talks to the daemon through `client`.
   - `hooks`: the harness hook handlers and the tool permission router. Talks to the daemon through `client`, the tool permission router included (see "Tool permission router").
   - `picker`: the TUI, with `wisp jump` and `wisp tmux-init`, its tmux keys. Talks to the daemon through `client`.
2. **App support**: `wire` (the API's request, response, event and error types) and `client` (the socket client, asking launchd to start the daemon, the hook spool).
3. **Domains**, top to bottom: `domain-orchestration`; `domain-status`; `domain-agent`, `domain-task`, `domain-setup`; `domain-worktree`, `domain-session`; `domain-repo`.
4. **Platform**: five sibling packages, none nested: `domain-platform-workflow` and `domain-platform-notification` (both import `domain-platform-events`), `domain-platform-events`, `domain-platform-policy`, `domain-platform-config`.
5. **lib**: `gateway/<system>` (one leaf folder per outside system) and `common` (no business meaning; holds `Actor`).

**Only `wispd` imports domains, with one exception.** `cli` and `picker` import exactly two domain packages, `domain-agent/caller` (who is calling, from this process's own evidence) and `domain-platform-policy/check`, to refuse an agent the commands that are the user's alone before they reach wispd. `db restore`, `daemon install` and `uninstall`, and `install-hooks` run while wispd is down or not yet installed, so they can't ask it. A local check only ever refuses, which "every signal can only restrict" allows (see "Who is calling"), and wispd checks again wherever the command reaches it. Neither package opens the store. Apps otherwise import `wire`, `client`, `common` and the gateways they use themselves (see "Gateways").

**Tests have two units of their own.** `testkit` (`lib/testkit`) is what tests in several packages share to run wisp for real: the test build, the sandbox (a fake HOME, a private tmux server, a wispd of its own) and a test wispd. It imports `client`, `wire`, gateways and `common`, never a domain, so an app's tests may use it; only test files may import it. `e2e` (`e2e/`, test files only) holds the black-box tests, which drive the built wisp, tmux and git, and may read or seed the database through the domains; nothing imports it.

Calls go down. News goes up as events: a lower domain records an event in the event log in the same transaction as its change, and a higher domain consumes it (see "Events"). Examples: agent's `turn.ended` and setup's `setup.failed` are consumed by status.

```mermaid
graph TD
  subgraph apps
    wispd["wispd"]
    cli
    hooks
    picker
  end
  subgraph domain
    orch["domain-orchestration"]
    status["domain-status"]
    agent["domain-agent"]
    task["domain-task"]
    setup["domain-setup"]
    worktree["domain-worktree"]
    session["domain-session"]
    repo["domain-repo"]
  end
  subgraph platform["domain-platform-*"]
    pworkflow["domain-platform-workflow"]
    pnotify["domain-platform-notification"]
    pevents["domain-platform-events"]
    ppolicy["domain-platform-policy"]
    pconfig["domain-platform-config"]
  end
  subgraph lib
    gateway["gateway/*"]
    common
  end
  cli -.->|socket| wispd
  hooks -.->|socket| wispd
  picker -.->|socket| wispd
  wispd --> orch
  orch --> status
  orch --> agent
  orch --> task
  orch --> setup
  orch --> pworkflow
  status -->|consumes turn events| agent
  status -->|consumes setup failed| setup
  status --> pnotify
  agent --> session
  task --> worktree
  setup --> worktree
  worktree --> repo
  pworkflow --> pevents
  pnotify --> pevents
  repo --> pconfig
  pevents --> gateway
  ppolicy --> common
  gateway --> common
```

Edges a package gets through another one aren't drawn (orchestration may import worktree, session and repo directly). Every domain also imports `domain-platform-config` (its own section), `domain-platform-policy` (checks before a change) and `domain-platform-events`; those edges aren't drawn either. Each domain also imports the gateways it uses: session uses `gateway/tmux`, worktree `gateway/git`, agent's Claude adapter `gateway/claude`, setup `gateway/scripts`, `domain-platform-notification` `gateway/notify`.

**Lower domains never import higher ones.** Where a lower domain needs to refer to a higher one's thing, it stores the id without interpreting it: a session is keyed by a task id but session never imports task; an agent stores its task's id but agent never imports task; setup's port block is keyed by a task id. Only orchestration, and the read composer in it, bring those domains together.

### Enforcement: deplint, READMEs and diagrams

How the layering is enforced:

- **Rules files.** `.deplint.rules.yml` at the repo root lists the packages and which may import which. Each domain has its own `.deplint.rules.yml` listing, for each folder, the sibling folders it may import (`'-'` for none).
- **A small tool in the repo**, `go run ./tools/deplint`:
  - `lint` checks every import (from `go list -deps -json ./...`) against the rules and fails on any import the rules don't allow, which also rules out cycles. Test files' imports count: an app's tests follow the app's rules, and the rules of `apps/cli`, `apps/hooks` and `apps/picker` list `testkit` for them. It also fails if a gateway folder imports another gateway; if an app other than `wispd` imports a domain package other than `domain-agent/caller` and `domain-platform-policy/check`, the local check's two (see "Layers"), even when its rules list that domain; if a file other than a test imports `testkit` ("testkit is for tests"), so it never reaches the binary; and if a package outside the rules' `exec` list (the gateways, `tools`, `testkit`, `e2e` and `common/testenv`) runs commands with `os/exec`.
  - `diagram` regenerates the Mermaid "Dependency diagram" in each domain's `README.md` between `%%dep` markers, and the package graph in `DEPENDENCIES.md` at the root.
- **CI** runs `lint`, then `diagram`, then `git diff --exit-code` on the rules files, `README.md`s and `DEPENDENCIES.md`, so a stale diagram fails.
- **Each domain's `README.md`** starts with a hand-written section: what the domain is, what it owns, and what it doesn't. The generated diagram follows. The cards on the design page are the first version of these sections.

### Domains and what each owns

| Package | Folder | Owns |
|---|---|---|
| domain-orchestration | add, archive, remove, rename, restore, resume, migrate, prune | The workflows behind each command (with a pivot); the only code that changes several domains at once. `prune` reuses archive and remove. |
| | view | The read composer (below) |
| domain-status | status | Each agent's status, reason, since, seen; ranking (moves here from the picker). A pane with no agent has no status. |
| | history | Status changes per agent, each recording its pane; kept 7 days; read by `wisp explain` |
| | notify | Whether to notify you: a status change to needs you or done waits 2 seconds; a newer status or focusing the pane drops it; then it builds the note (task, status and reason, conversation name, face) and raises `notification.requested`. Replaces `_notify`. |
| domain-agent | agent | A line of work run by a harness: harness name, owner pid and start time, current pane id, resume command and folder, restore state, token hash |
| | conversation | Per harness session id: transcript path, name and naming reminders, recap, last prompt and reply |
| | turn | Harness events turned into facts about the agent's turns: `turn.started`, waiting on you, `turn.ended`, compacted |
| | harness | The adapter interface and one adapter folder per harness (`harness/claude` now) |
| | caller | Who is calling (see "Who is calling"); issues and checks agent tokens |
| domain-task | task | Name, folder, outcome line, brief; dormant; archived is derived from its worktrees; ready to remove (`wisp done`) |
| | members | Which worktrees belong to which task (the task owns the link) |
| | subtasks | Parent and sub tasks; whether a task is in an agent's scope |
| domain-setup | ports | The task's port block |
| | runs | Setup and teardown runs per worktree, their state and staleness |
| domain-worktree | worktree | One checkout of a repo: path, branch, archived, adopted, missing, last activity, last commit |
| | trash | Removed worktrees waiting to be purged |
| domain-session | session | A tmux session per key (a task id): tmux tag (`@ws_session`), tmux name, stopped, last window |
| | pane | wisp's pane id (`@ws_pane`), tmux pane id while live, window, focus |
| | snapshot | The session's windows and layout, for restore |
| domain-repo | repo | A repo's identity (remote URL), short name, main checkout, windows; found on disk as today |
| | scripts | Each repo's `setup` and `teardown` scripts |
| | permissions | Each repo's Claude permission rules (for the router) |
| domain-platform-workflow | run, activity, lock | The workflow engine |
| domain-platform-notification | channel | Delivery channels, each a consumer of `notification.requested`: desktop now (`gateway/notify`), phone later |
| domain-platform-events | log, consumer | The event log and consumer positions (see "Events") |
| domain-platform-policy | policy, check | The policy file and the checker every domain calls |
| domain-platform-config | config | Finds, reads, splits and watches `config.toml` |
| common | actor | `Actor{User, Agent}`, carried in the request's context |

Every domain also has a `config` folder for its own section of `config.toml` (see "Config").

### Inside a domain

Each entity folder, for example `domain-worktree/worktree/`:

| File | Job |
|---|---|
| `worktree.go` | The domain type (the DTO), plain Go, no SQL |
| `queries.sql` | The folder's SQL, read by sqlc |
| `db/` (generated) | sqlc's typed functions and row structs; only this folder's query and mutate services call them |
| `codec.go` | Row to domain type and back; nothing else touches columns |
| `query.go` | Read-only service, including batched reads keyed by ids that return maps (`ForIDs(ids) map[ID]Worktree`) |
| `mutate.go` | Create, update, delete, always inside a transaction the caller passes in |
| `service.go` | The public API: the domain's rules on top of query and mutate; calls the policy checker before a change |

Other domains import only the public service and the domain type. sqlc's config lives at the repo root, one entry per folder; CI fails if generated code is out of date.

### Config

You keep one `~/.config/wisp/config.toml`.

- `domain-platform-config` finds the file, checks it's valid TOML, splits it into sections without interpreting them, and watches it for changes.
- Each domain's `config` folder declares its section's type and defaults, decodes its section, and warns about unknown or renamed keys, as today's loader does:

| Section | Owner |
|---|---|
| `tasks_dir`, `[task]` (including the `claude_settings` rename) | task |
| `default_base_ref` | worktree |
| `[repos.<url>]`: `setup`, `teardown`; the old hook names | repo |
| `exec` | setup |
| `windows` | session |
| `[restore] allow` (harness names; unknown ones warned about) | agent |

- **Reloads**: the daemon re-reads the file when it changes. If any domain rejects its section, every domain stays on the last good version and the error is reported in `wisp doctor` and the picker.
- **Old hook names**: `before-worktree-remove` becomes `teardown`. `after-worktree-rename` keeps running, with a warning, until your scripts name databases by display id (see "Setup"). The other eight hook names no longer run; each gets a warning saying so.

### Reading: one composer

`domain-orchestration/view` builds the row every UI shows:

```go
type Facts struct { // gathered once, the same way every time
    Tasks      []task.Task
    Members    map[task.ID][]worktree.ID
    Worktrees  map[worktree.ID]worktree.Worktree
    LastCommit map[worktree.ID]time.Time
    Live       map[task.ID]bool          // from session, keyed by task id
    Ports      map[task.ID]setup.PortBlock
    Setup      map[worktree.ID]setup.State
    Agents     map[task.ID][]agent.Agent
    Statuses   map[agent.ID]status.Status
    Runs       map[task.ID]workflow.Run  // unfinished or parked runs
    // ...
}

func (c *Composer) Gather(ctx context.Context) (Facts, error) // the I/O half: batched reads
func Assemble(f Facts, now time.Time) []Item                  // pure, table-tested

type Item struct { // what wire sends; named fields, no embedding
    Name      string     `json:"name"`
    Outcome   string     `json:"outcome"`
    Dormant   bool       `json:"dormant"`   // task.Dormant, only called here
    Attention string     `json:"attention"` // status.MostUrgent
    Agents    []AgentRow `json:"agents"`
    Run       *RunRow    `json:"run,omitempty"`
    // ...
}
```

Rules stay with their owners (`task.Dormant` takes "live" and the last activity as arguments; ranking lives in `status`). `Assemble` is the only caller of those rules for display. There is no partial gather. Any cache (for example of last commit times) lives inside `Gather`, so every UI sees the same staleness. `wisp list`, `wisp info` and the picker all render `Item`s.

### Writing: workflows

The code in `domain-orchestration` behind each command is a **workflow**, as in Temporal: one input, one result, and a list of **activities**.

```go
type Input struct { Task string; Repos []string; Brief string; Env []string } // the caller comes from ctx
func (w *Add) Plan(ctx context.Context, in Input) ([]workflow.Activity, error)
```

- **Policy first**: every domain service an activity calls checks `policy.Check(ctx, resource, action, attrs)` before changing anything, so a workflow can't skip it. The checker reads the caller from the context; with none, it refuses.
- **A run keeps its caller**: the run stores the actor that started it, and a resumed run restores it into the context, so a run an agent started is still checked as that agent after a reboot. The daemon's own chores run as a `system` actor.
- **No code below the apps exits the process.** Failures are typed errors with a code (`not_found`, `refused_for_agent`, `conflict`, `parked`, ...). The daemon returns them over the API; the CLI maps each code to an exit code and message.
- **Every command that touches git, tmux or scripts runs as a workflow.** Database-only changes run in one transaction without one.

**The workflow engine** (`domain-platform-workflow`) borrows Temporal's names, not its machinery: it doesn't replay. A run's activities are planned when it starts and saved; resuming continues from the first unfinished one, so workflows are ordinary Go with no determinism rules.

- **Tables**: `workflow_runs` (workflow name and version, task id, input JSON, the caller and the caller's environment JSON, state, pivot activity, owner pid, epoch, times), `workflow_activities` (the whole plan, written at the start: seq, name, kind, state, attempts, output JSON, error), `workflow_locks` (one unfinished run per task id, as Temporal keeps a workflow id unique while it runs).
- **Activity kinds**:
  - **Local**: database only. Commits in the same transaction as its checkpoint and its events, so `event` is also wisp's outbox. (Temporal has "local activities" too.)
  - **Checked**: git, tmux, files. Has a probe, owned by the domain that owns the thing it checks (for example "a worktree exists at this path on this branch"). "Started" is committed before the activity runs; on resume the probe decides whether it happened.
  - **Unchecked**: scripts that can't be probed (setup and teardown). Rerun on resume, and the run's output says so.
- **Running**: the daemon runs activities in order, retrying a failing one with backoff. A run is claimed by compare-and-set on `epoch`; every write checks it.
- **Environment**: a run's activities use the environment of whoever started it (your shell, an agent, or the picker), sent with the request. It's stored with the run so a resume after a reboot still has it, and wiped when the run reaches an end state. The daemon's own chores (resumes it starts, purging the trash, backups, pruning) use the fixed environment from the launchd plist; a resumed run uses its saved one.
- **Resuming**: when the daemon starts, it resumes every unfinished run by itself.
- **The pivot**: each workflow names its pivot activity (saga terms: compensatable activities before it, retriable ones after it).
  - **Ctrl-C before the pivot**: the CLI asks the daemon to cancel; the daemon finishes the current activity, then undoes the finished ones in reverse. Each undo checks first and refuses to destroy changed or unexpected state (git-style).
  - **Ctrl-C at or after the pivot**: the daemon finishes the run. The CLI says "past the point of no return; finishing" and keeps showing progress.
  - **A second Ctrl-C** makes the CLI stop watching and exit; the run continues in the daemon. `wisp workflow show <id>` watches it again.
  - **Forward-only workflows** (`restore`, `resume`, `prune`) put the pivot at their first activity: Ctrl-C stops after the current one, nothing is undone, and running them again picks up.
  - `add` has no pivot. For `remove`, the pivot is moving the worktree to the trash; teardown runs before it.
- **Parked runs**: a run stops and waits for you only when going on would mean deciding for you: an undo that would destroy your work, a probe that finds neither outcome (the folder exists on another branch), an activity that keeps failing after its retries, or an activity after the pivot that runs past its time limit. Parked runs show in the picker's task row and in `wisp doctor`; you act with `wisp workflow show|resume|cancel <id>`, and `wisp workflow list` lists runs. The picker never resumes or cancels runs; it keeps all its other actions (archive, remove, start, rerun setup, create), which start workflows in the daemon.
- **End states**: completed, cancelled (undone), failed (undo ran). A run's rows are deleted 30 days after it reaches an end state; its events stay in the event log.
- **Upgrades**: a run records its workflow's version; the daemon resumes a run with the version it started under, or parks it if that version no longer exists.
- **Replaces**: `add`'s delete-on-failure, `migrate`'s three progress columns (converted once by a migration), and the detached `_cleanup`.

### Events

A lower domain tells a higher one about a change through the event log, owned by `domain-platform-events`. It is a durable event log with SQLite in place of a broker such as Kafka.

- **Outbox and offsets**: `event` is the outbox. A domain writes its event in the same transaction as its change, and the same rows are the log consumers read, since there's no broker to relay to. `event_consumer` holds each consumer's position, the job a broker's consumer offsets do, so a consumer catches up after a crash.
- **The envelope**: each row has `id` (`qid::event:<uuidv7>`), `type` (a plain name such as `status.changed`, with no version), `schema` (the envelope's format, which has one value), `partition_key` (for example the agent's id), `payload` (JSON), `produced_at`, and `source` (you, the agent if one was acting, the task, the flow run and request ids).
- **Payloads**: one Go struct per type, owned by the domain that emits it and registered with its partition key. Validated when written. Payloads only gain optional fields; a change that would break a consumer becomes a new type, and the old type stays registered, marked deprecated, so old rows still read.
- **Writing**: the lower domain writes the event in the same transaction as its change.
- **Consumers**: each has a name and a row in `event_consumers` with the last event it handled. It may skip types it doesn't need and must be safe to see an event twice. The daemon dispatches new events after each commit and catches each consumer up from its position when it starts.
- **First events**: `status.changed` (status), consumed by `status/notify`; `notification.requested` (`domain-platform-notification`'s type, raised by `status/notify`), consumed by each delivery channel; `turn.started`, `turn.ended` and `setup.failed`, consumed by status.
- **Later, when a consumer needs it**: a dead-letter table that blocks only the failing partition key, so order is kept, `wisp events retry`, and a generated `EVENTS.md` catalog checked in CI. Until then a failing consumer retries, logs, and shows in `wisp doctor`.

The three logs, each with one job:

| Log | Job | Volume | Kept |
|---|---|---|---|
| `event` (event log) | The history: what happened and who did it; each event names its run; also the source for events up | Dozens a day, plus agent activity | For good (agent activity events may be pruned once every consumer is past them; builder's call) |
| `status_history` | Every status change of every agent, for `wisp explain` | High | 7 days |
| `workflow_run` / `workflow_activity` | The to-do list of work in progress, for resuming | Per command | 30 days after an end state |

### The daemon

- **Same binary.** `wispd` is `wisp _daemon`, so an upgrade replaces daemon and clients together.
- **Owns**: SQLite (the only writer), the workflow runs, hook-event handling, status checks (today's status-line `check`), notifications with their delay, cleanup and purge, session snapshots, daily backups, config reloads, event dispatch.
- **Started by launchd at login.** `wisp install-hooks` writes `~/Library/LaunchAgents/dev.wisp.daemon.plist` and loads it: `RunAtLoad`, `KeepAlive` (restart after a crash within seconds), `PATH` and wisp's tmux setting copied from your shell at install time, stderr to `~/.local/state/wisp/logs/wispd.log`. The daemon never exits when idle.
- **When it's down**: commands and the picker ask launchd to start it (`launchctl kickstart`) and wait up to 2 seconds, then print the end of its log if it's still down. Hooks and the status line kick it and don't wait.
- **One instance**: an `flock` on `~/.local/state/wisp/wispd.lock`, held for the daemon's life.
- **Socket**: `~/.local/state/wisp/wispd.sock`, mode 0600; the daemon checks the peer's user id.
- **API**: HTTP and JSON under `/v1/`, every request and reply carrying the build. Endpoints follow the commands one for one, for example `POST /v1/tasks` (add), `POST /v1/tasks/{id}/archive`, `GET /v1/tasks` (list), `GET /v1/tasks/{id}` (info), `POST /v1/hooks/{harness}`, `GET /v1/runs/{id}` (watch a run's progress), `POST /v1/runs/{id}/cancel`, `GET /v1/watch`. Debuggable with `curl --unix-socket`.
- **Wire types**: package `wire` holds every request, response, event and error type that crosses the socket. Domain types never go on the wire directly.
- **Watch**: `GET /v1/watch` streams a full snapshot of `Item`s tagged with the daemon's epoch and a sequence number, then whole-row changes. A watcher that falls behind is told to start over from a fresh snapshot. The picker stops polling.
- **Reads**: `wisp list`, `wisp info` and the picker read only through the daemon. If it can't start, the command fails and shows the end of the daemon's log.
- **Upgrades**: when its binary changes on disk, the daemon finishes the current activity of each run, stops and exits; launchd starts the new one, which resumes from the journal. A client whose build differs from the daemon's asks it to restart.
- **Hooks never block**: a hook gives the daemon 30 ms. Past that, it writes the event as one file in a spool folder (no fsync), kicks the daemon, and exits 0. The daemon reads the spool on start, drops duplicates by event id, and never lets an older event overwrite a newer status. `UserPromptSubmit` waits for its answer (the conversation name); if the daemon doesn't answer in time, the prompt goes through unnamed.
- **Tool permission router** (`PreToolUse`): goes through the daemon like every other hook. The daemon finds the task and repo from the folder path (`~/.wisp/tasks/<task>/<repo>`) and answers with that repo's permission decision and the repo's own hook commands to run. The rules and hooks come from the worktree's checked-in `.claude/settings.json`, as today, read by `domain-repo/permissions` (later also the scope rules, which need the daemon's facts). **The hooks app runs the repo's hook commands itself**, in the repo's folder with the agent's environment and Claude's timeouts, exactly as `taskhook.Route` does today, because they read Claude's JSON on stdin and can take seconds (a repo's node hooks, for example). The 200 ms limit is only for the daemon's answer. If the daemon doesn't answer in time: `PreToolUse` answers "ask", so Claude asks you, never allowing silently and never blocking outright; `PostToolUse`, which has no "ask", spools the event and exits 0. Its `hook_blocked` events are recorded like any other hook event.

### Agents and harnesses

**What an agent is**: a line of work run by a harness, not a process.

| What happens | Same agent? |
|---|---|
| wisp restores it after a reboot | Same (new process, new token secret) |
| `/clear` in a running Claude | Same agent, new conversation |
| Compaction | Same agent, same conversation |
| You quit, then resume one of its conversations (`claude --resume`, `--continue`) in any pane | Same agent, if that conversation belonged to an agent that isn't running |
| A fresh start in a pane | New agent, fresh status history |
| Resuming a conversation whose agent is still running elsewhere | New agent |

Conversations are keyed by (agent id, the harness's session id). For a harness without conversations, a new process is a new agent unless wisp restored it.

**Harness adapters** live in `domain-agent/harness`, one folder each, behind one interface:

- **Required**: recognise its process (for example Claude by `argv[0]`), and give the commands to start it fresh and to resume a conversation. wisp starts every agent through `wisp agent <harness> -- …`, which hands it its token.
- **Optional, declared by the adapter**: turn events from hooks; conversations (id, transcript, name, recap, last prompt); a live status check (`claude agents`); installing its hooks.
- **Reporting by hand**: a harness whose adapter has no turn events or resume can report through `wisp agent status <working|needs_you|done|idle|none> [--reason …]` and `wisp agent set-resume -- <command…>`, which replace today's `wisp pane status` and `wisp pane set-resume`.
- **Conformance suite**: one suite every adapter must pass, run against the real harness where it's installed and against recorded hook payloads and transcripts otherwise.
- `gateway/claude` holds Claude's raw formats (hook input, transcript files, `claude agents` output, settings files); `harness/claude` turns them into the interface. omp stays restore-only (a name in `restore.allow`) until someone writes its adapter.

### Who is calling

The daemon decides; the client never claims an identity. The caller's type lives in `common`, it is decided at the apps' edge, and the policy is checked in one place, so there is no access domain.

- **The caller**: `common.Actor{User, Agent}`. `User` is always you; `Agent` (agent id and task id) is set when an agent is acting. Events record both, as every agent-identity standard does (RFC 8693's `sub` and `act`).
- **Where it's decided**: `wispd` runs `agent.Caller(ctx, peer)` once per request, at the edge, and stores the result in the request's `context.Context`. Nothing below asks again. Go's `context` docs use a stored user as their example, and Kubernetes does the same.
- **Agent token**: when wisp starts an agent (the `wisp agent <harness> -- …` wrapper, or Claude's `SessionStart` hook writing to `CLAUDE_ENV_FILE`), it issues `wa1.<agent-id>.<secret>` in `WISP_AGENT`, in the agent's own process only, never the pane's shell. The agent row stores its hash. Clients send it in a `Wisp-Agent` header. Restore issues a new secret for the same agent id.
- **Parent-process check**: the daemon reads the caller's pid from the socket and walks its parents (about 50 µs), asking each harness adapter whether it recognises a process.
- **Decision**: a caller is an agent if it sends any token, valid or not, has a known harness among its parents, or has `AI_AGENT` set. Otherwise it's you. `CLAUDECODE` alone no longer counts: Claude Code's IDE terminals set it too. Every signal can only restrict.
- **Which agent and task**: the daemon matches the caller's parents against each pane's first process (`#{pane_pid}`) to find the pane, then the agent and its task. `$TMUX_PANE` is a hint only.
- **You have no token**: only your user can reach the socket (mode 0600, peer uid checked), and on one account an agent could read a user token, so it would prove nothing.
- **Fail closed**: a check with no caller in the context is refused.

**The policy** is a file embedded in the binary, shaped like a Cerbos policy (resource, action, effect, role, condition), with a small checker in `domain-platform-policy`. No Cerbos server: Cerbos runs as its own policy server, which wisp's ten or so rules don't justify; moving to it later would be mechanical. Conditions are named Go functions (for example "the target task is in the caller's scope"); the calling domain passes the facts they need.

**What an agent may do**, by scope. An agent's scope is its task and its sub tasks, transitively:

| | Own task | Its sub tasks | Anything else |
|---|---|---|---|
| add a repo, rerun setup, set the outcome line, name its conversation | yes | yes | no |
| remove a worktree | only ones its task's agents added | yes | no |
| propose removal (`wisp done "<reason>"`) | yes | yes | no |
| archive, rename, resume, remove the whole task | no: it proposes, you remove | yes | no |
| lose work (`--force`, `--allow-unpushed`) | no | no | no |
| switch your terminal (attach, the picker) | no | no | no |

Reads (`wisp list`, `wisp info`) are open to everyone. For you, the only guard is the one for everyone: no lost work without an explicit flag. `wisp title` stops refusing you; it fails only where there's no conversation to name.

- **Sub tasks**: `task.parent_id` records the task whose agent created it. Removing or archiving a parent leaves its sub tasks alone: removing clears their `parent_id`, and they become yours. The picker indents sub tasks under a live parent; `wisp info` lists parent and sub tasks.
- **`wisp done "<reason>"`** marks a task ready to remove; the picker shows it with the reason, and you remove it with one key and a confirmation.
- **Known gap**, accepted for now: an agent that unsets its token and detaches from its own process tree, or asks tmux to run a command for it, looks like you. `wisp install-hooks` adds Claude permission rules denying `tmux` subcommands that run things (`run-shell`, `send-keys`, `new-window`, `split-window`, `respawn-pane`). Stronger boxing is pinned (see "Pinned for later").
- A user command with no terminal (a tmux key binding, cron) counts as you.

### Setup: ports, setup and teardown

- **Port block**: assigned at a task's first setup, the lowest free number; freed by remove. Scripts get `WISP_NUMBER` as today.
- **Scripts per repo**: `setup` (as today) and `teardown` (runs before the worktree goes to the trash; today's `before-worktree-remove`). Both run with the run's environment, the config's `exec` prefix, and a log per run.
- **Task ids for scripts**: wisp passes `WISP_TASK_QID` and `WISP_TASK_DISPLAY_ID` (see "Ids"). Per-task resources are named by the display id, so renaming a task renames nothing outside wisp. wisp never touches Postgres itself, and `WISP_NAME` stays. Switching `lib.sh`'s `db_name` to `appdb_<display id>` is your step, together with a one-time script in the repo (`scripts/setup/rename-databases.sh`) that renames today's databases to match; until you do both, `after-worktree-rename` keeps running so no database is orphaned. After that, `backend-rename.sh` is no longer needed. The wisp skill's "Backend's is `appdb_<task>`" becomes "the database `wisp info` shows"; `wisp info` prints it.

### Gateways

One leaf folder per outside system, each a concrete type in that system's own terms. `wispd` builds the ones the domains use; an app uses one directly only for work it does itself, outside wispd (below the table):

| Gateway | Wraps |
|---|---|
| `gateway/tmux` | All 33 tmux commands wisp runs, and tmux's quirks (the `.` renaming, `=name:` targets, user options). No other package runs tmux. |
| `gateway/git` | worktree add/remove/list, branches, last commit time |
| `gateway/claude` | Claude's hook input, transcripts, `claude agents`, settings files, the skill, the trust entry |
| `gateway/scripts` | Running setup and teardown scripts with their environment, `exec` prefix and log |
| `gateway/notify` | The notifier app |
| `gateway/sqlite` | Opening the database, transactions, migrations, backups |
| `gateway/launchd` | Writing, loading and kickstarting the daemon's launch agent |

No clock gateway: functions that care take `now` as an argument.

**The gateways each app uses directly, and why.** `.deplint.rules.yml` lists the same ones per app.

| App | Gateway | Why |
|---|---|---|
| `picker` | `gateway/tmux` | Switching your terminal's client between sessions and panes, its `_wisp` session, and the `prefix + s` and `prefix + N` keys `wisp tmux-init` binds: the picker's own work, in your terminal |
| `picker` | `gateway/process` | Running the wisp commands its keys start, and running the wisp on disk in its place after an upgrade |
| `picker` | `gateway/git` | Counting a task's unsaved work before it offers to remove it, and finding a repo's main checkout to run `wisp add` from |
| `hooks` | `gateway/tmux` | Reading the pane a hook or `wisp pane` runs in, which it names to wispd |
| `hooks` | `gateway/process` | Finding the agent's own process (its pid, arguments and start time), which wispd records to resume it |
| `hooks` | `gateway/claude` | Claude Code's hook input and signals, its command line, its settings format, and which paths a tool call may touch |
| `hooks` | `gateway/scripts` | The router runs each repo's own hooks itself, in that repo's folder (call 1 in "Calls made for the build"), so a slow hook never holds wispd |
| `cli` | `gateway/sqlite` | `db restore`, which runs while wispd is down, and the move of ws's old state, which runs before wispd opens the store |
| `cli` | `gateway/launchd` | `daemon install`, `uninstall` and `status`, `doctor`'s launchd state, `db restore`'s check that launchd hasn't loaded wispd, and telling "not installed" from "not answering" |
| `cli` | `gateway/scripts` | `wisp _setup` and `wisp setup` run setup's scripts, with their lock and log, in the task's setup window or your terminal, not in wispd (call 4) |
| `cli` | `gateway/claude` | `install-hooks` trusts the tasks folder in Claude's state file; `wisp agent` tells wispd which conversation the command resumes |
| `cli` | `gateway/process` | Its own executable's path, for the commands it writes; `wisp agent` running the agent's command in its own place; the terminal in the setup window; `prune`'s disk use |
| `cli` | `gateway/tmux` | `wisp add` attaching your terminal to the new task's session |
| `cli` | `gateway/git` | `prune` showing each candidate's unsaved work |

Each is work the app does in a terminal or pane of yours, in a Claude Code hook, or while wispd is down.

**Tests run the real thing in a sandbox**: tmux on a private socket, git in a temp folder, scripts and transcripts as temp files. The notifier has a recorder fake. Each gateway has a test-only option that makes a named operation fail (for example tmux `new-session`). Pure rules (`Assemble`, dormant, ranking, flow planning, the access policy) are table tests with no gateway. Tests never run tmux against the default server and never signal processes they didn't start.

### Ids

Ids are:

- **qid**: every entity's identity, `qid::<type>:<uuidv7>` (`qid::task:…`, `qid::worktree:…`, `qid::agent:…`, `qid::pane:…`, `qid::run:…`, `qid::event:…`). Used everywhere inside wisp: database, events (payload fields and partition keys), the API, logs and tmux options. One `qid.Qid` type in `common` parses and checks the format; each domain has its own typed id (`task.ID`, `agent.ID`), so the compiler stops one being passed as another. A lower domain that stores a higher domain's id without interpreting it stores a plain `qid.Qid`.
- **display id**: 8 lowercase base32 characters, stored beside the qid, for what people and agents read and type: `wisp info`, `wisp explain <display id>`, `wisp runs show <display id>`, notifications. It's also the safe name in outside systems such as Postgres database names. No separate slug. Task folders keep the task's name (`~/.wisp/tasks/<task>`), as today, so `rename` still moves the folder.
- **Existing rows**: today's 8-character ids become their display ids, so nothing you've seen changes. Each row gets a UUIDv7 derived from its `created_at`, the way old UUIDv4 ids can be given deterministic UUIDv7s. Events' integer ids get UUIDv7s the same way, in order.
- **Names** stay your main handle for tasks (`wisp archive ENG-1`); display ids are for things without a name.

### Data model

Proposed tables, each owned by one folder. Every table name is singular (`task`, not `tasks`), and today's tables are renamed to match. Every `id` column holds a qid, and every entity table also has a `display_id`. Diagram and full columns on the design page. Solid lines in the diagram are foreign keys inside one domain; dotted lines are ids a lower domain stores without interpreting.

| Table | Owner | Columns |
|---|---|---|
| `task` | task | id, name, parent_id, folder, about, done_reason, done_at, created_at |
| `task_member` | members | task_id, worktree_id |
| `worktree` | worktree | id, display_id, repo, repo_name, name, path, archived, adopted, missing, added_by, created_at, last_activity_at |
| `port_block` | setup/ports | task_id, number, assigned_at |
| `setup_run` | setup/runs | id, worktree_id, pane_id (the setup window it runs in), script (setup or teardown), started_at, finished_at, exit_code, log_path, lockfile_hashes |
| `session` | session | key (a task id), tmux_id, tmux_name, stopped, last_window |
| `pane` | pane | id (`@ws_pane`), session_id, tmux_pane, window, created_at |
| `snapshot` | snapshot | session_id, layout JSON, taken_at |
| `agent` | agent | id, task_id, pane_id, harness, owner_pid, owner_started, resume_command, resume_cwd, restore_state, token_hash, started_at, ended_at |
| `conversation` | conversation | agent_id, session_id, transcript_path, name, name_pending, name_set, name_checked_goal, last_prompt, last_reply, recap, recap_at, started_at |
| `status` | status | agent_id or setup_run_id (exactly one), status, reason, since, seen |
| `status_history` | history | id, agent_id, setup_run_id, pane_id, task, at, from_status, to_status, reason, origin (hook, check, focus or setup) |
| `pending_notification` | status/notify | agent_id, status_since, due_at |
| `event` | platform-events | id, type, schema, partition_key, payload, produced_at, source |
| `event_consumer` | platform-events | consumer, last_event_id |
| `workflow_run`, `workflow_activity`, `workflow_lock` | platform-workflow | as above |

Notes:

- `worktree.name` is the worktree's name, not necessarily its git branch (rename without `--branch` keeps the branch); it keeps its meaning.
- Repos stay discovered on disk and in `config.toml` as today (`findRepo`); there's no repos table.
- Today's `pane` row splits across `pane`, `agent`, `conversation` and `status`; each existing pane row with an agent becomes one agent with one conversation. Today's `task` row splits across `task`, `port_block`, `session` and `snapshot`; `is_task` goes (all 9 rows are tasks). `worktree.task_id` moves to `task_member`.
- A setup window has no agent: its status is its setup run's, and the window shows the newest run recorded in it (`setup_run.pane_id`). `status_history.task` keeps the task's name, so history outlives its task.
- Existing events keep their history: each row's `kind` becomes `type`, its task, repo and detail go into `payload`, and its actor columns go into `source` (`actor_pane` mapped to the pane's agent where known). The worktree-remove rule reads `source` the same way it reads the actor columns today.
- `parent_id` is backfilled from the event log, which records who added each task.

### Getting there, in stages

Each stage is one PR (or a few), merged and installed before the next, with wisp working throughout. Before any schema migration, wisp copies the database as it was to `backups/wisp-before-<N>.db` (N is the newest migration it applies) and keeps it for good; rolling a stage back means installing the previous build and restoring that copy (`wisp db restore <path>`). There are no down-migrations; each stage's PR says how to roll back.

1. **Structure and deplint.** Empty `domain-*`, `gateway/*`, `wire`, `client` packages; `tools/deplint` with rules that allow today's imports through an explicit list that shrinks with each stage; READMEs and generated diagrams; CI.
2. **Gateways.** Move all tmux, git, Claude, script and notifier calls behind `gateway/*`; remove direct tmux calls from `command/`.
3. **Domains, one at a time, bottom up**: the platform packages (config split, events, policy with today's rules and an in-process caller check), repo, worktree, setup (`WISP_TASK_QID` and `WISP_TASK_DISPLAY_ID`, setup and teardown scripts, hook names), task (with sub tasks and `wisp done`), session, agent with the Claude adapter, status with `status/notify`, notification channels. sqlc, codec, query, mutate, service and schema migrations per domain.
4. **Errors instead of exits** in the moved code; apps own exit codes.
5. **The composer** (`view`), used by `list`, `info` and the picker in-process.
6. **Workflows**, running in-process at first: `add`, `remove`, `migrate`, then the rest. Migrate's columns converted.
7. **The daemon**: launchd agent, socket, API, wire types, hook spool, caller identity with tokens; workflows, hooks, notifications, cleanup and backups move in.
8. **The picker on watch**; polling removed.
9. **The apps take their code.** command, pick, taskhook, config, log and skill move into apps/cli, apps/hooks, apps/picker and apps/wispd; tests into lib/testkit and e2e/; the legacy rules go.

## Calls made for the build (2026-12-10)

You went to sleep before the reviewer's pass came back, and asked me to decide blocking questions and note them. Each is reversible.

1. **The router still runs each repo's hook commands**, in the hooks app, not the daemon; rules and hooks still come from the worktree's `.claude/settings.json`; the daemon's 200 ms limit applies only to its own answer (see "The daemon"). Why: a repo's node hooks can take longer than 200 ms and must keep running.
2. **Task folders keep task names**; only database names use the display id (see "Ids"). Why: moving every live task folder would stop sessions and move agents' working folders for no gain.
3. **The scope table stands as you approved it**, including the `parent_id` backfill from the event log. The anti-goal now points at that table instead of "anything it can't do today".
4. **Setup stays in its tmux `setup` window.** `add`'s setup activity is "start setup in the `<repo>:setup` window" (checked: the window exists), so `add` doesn't wait for `pnpm install`. The window runs `wisp _setup`, a client that tells the daemon when setup starts and finishes; the daemon writes `setup_run` and raises `setup.failed`. A failed setup shows ✗ with `r` to retry, as today, and never parks the run. Teardown in `remove` runs in the daemon as an unchecked activity and is waited for.
5. **Scope is worked out once, at the daemon's edge.** `wispd` asks agent for the caller, then asks task for that agent's scope, and stores both in the `Actor`: `Scope{Tasks, Worktrees}`, the ids of the tasks in scope and their worktrees. Domains below task check ids against it without importing task. A worktree records who added it (`worktree.added_by`, the actor's JSON) for the "only ones its task's agents added" rule. A resumed run works its scope out again.
6. **wisp doesn't rename databases.** It passes `WISP_TASK_QID` and `WISP_TASK_DISPLAY_ID` beside `WISP_NAME`, ships `scripts/setup/rename-databases.sh`, and keeps `after-worktree-rename` working until you switch `db_name` (see "Setup").

## Pinned for later

Discussed and deliberately left out of this design:

- **Boxing agents in**: running each agent under Claude Code's sandbox (Seatbelt on macOS), with writes limited to its scope's folders, only the daemon's socket reachable, `allowUnsandboxedCommands: false`, and a short list of commands run outside the box (`gh`, `git fetch/pull/push`, `docker compose`). Needs a test on this machine first: tmux and daemon sockets, Postgres on localhost (`allowLocalBinding` opens every localhost port), `git commit` in a worktree, `gh`.
- **Router rules for scope** outside wisp's own commands: denying file edits and `git` outside the folders in scope, tmux kill and run commands outside sessions in scope, pattern kills (`pkill`, `killall`), and git commands that change other tasks' refs (`branch -D/-m/-f`, `update-ref`, `push` to branches outside scope, `worktree remove/prune`, bare `stash`/`stash pop`/`stash drop`).
- **A clone per task** borrowing objects from a wisp-owned mirror, instead of worktrees: full git isolation, but a large migration for a risk not yet seen.
- **Event extras**: dead letters, `wisp events retry`, the generated catalog.
- **Commands you type with `!` in a Claude session.** wisp refuses them as an agent's, because nothing on the machine tells them apart: checked on 2026-12-11, a `!` shell and a tool call's shell have the same parent (`claude`), no terminal, and the same variables (`AI_AGENT`, `CLAUDECODE`, `CLAUDE_CODE_*`). So you can't remove the task you're in from inside it. Two ways out:
  - **From the daemon (stage 7b):** every tool call passes the permission router's `PreToolUse` hook first, but a `!` command never does. So a caller in an agent's process tree that the daemon saw no `PreToolUse` for in that conversation was typed by you. A call you approved at a permission prompt counts as yours too. If the router couldn't reach the daemon, its hook answers "ask", so you approved the call. Needs a test that `!` commands really skip `PreToolUse`.
  - **Ask Claude Code** to mark `!` commands, for example with a variable. That would be the clean signal, and it doesn't depend on wisp.

## Left to the builder

- Exact file names beyond those above; the order of domains inside stage 3 where it doesn't matter.
- sqlc configuration and how generated code is checked in CI.
- Retry and backoff numbers; time limits for steps after a pivot; the spool's file format and folder.
- The full endpoint list and wire type fields, following the commands.
- The exact typed error codes and their exit codes.
- How each stage's temporary seams look (for example in-process workflows before the daemon).
- The shape of each gateway's test-only failure option.
- Whether turn events are pruned from the event log, and when.
- The exact Claude permission rules `wisp install-hooks` writes to deny tmux run commands.
- `tools/deplint`'s implementation, keeping the rules-file format above.
