# wisp stage 3a: platform packages — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Move config loading, the event log and today's agent rules into `domain-platform-config`, the domains' `config` folders, `domain-platform-events` and `domain-platform-policy`, with no change in behaviour.

**Architecture:** First slice of the design's stage 3 ("domains, one at a time, bottom up"). Today's `config`, `event` and `command/actor.go` become thin callers of the new packages, so `command/` keeps working unchanged. Event envelope changes (qids, `type`, `partition_key`, `source`) and the daemon's caller identity are later slices; this one only moves code and gives it its owners.

**Tech Stack:** Go 1.24, github.com/BurntSushi/toml, SQLite through `store`, `tools/deplint`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md` (sections "Config", "Events", "Who is calling", "Domains and what each owns"). Earlier stages: `2026-12-10-wisp-layered-architecture-plan.md`.

## Global Constraints

- No behaviour change: every warning, error message, default and exit code a user or agent sees stays byte-for-byte the same. Existing tests keep passing unchanged, except for import paths.
- No schema migration in this slice.
- Domain packages import only what `.deplint.rules.yml` allows: a domain's `config` folder imports `domain-platform-config` and `common/*` only; `domain-platform-*` packages import `common/*`, `gateway/*` (events: `gateway/sqlite` only if needed) and the platform packages the root rules list. Legacy units (`config`, `event`, `command`, ...) may import the new packages; add each new edge to the legacy unit's allow list.
- Stage 1 made the platform folders (`domain-platform-config/config`, `domain-platform-events/log` and `consumer`, `domain-platform-policy/policy` and `check`); fill in code beside their `doc.go`. Each domain's new `config` folder is a new folder: add it to that domain's `.deplint.rules.yml` as `config: ['-']`, and let the domain's other folders import it only when they need to. Run `go run ./tools/deplint lint` and `go run ./tools/deplint diagram` and commit regenerated files.
- Commits end with the `Co-Authored-By:` line the harness gives you.
- Never run wisp against real state (`~/.local/state/wisp`, `~/.config/wisp`, the default tmux server). Tests use temp dirs.

## Review Focus

1. A config file with an unknown key in one section (`[repos.x] stup = []`) still gets exactly today's warning text, once.
2. A config file with old hook names (`before-workspace-create`) gets today's rename warnings, in today's order.
3. No config file at all still yields today's defaults (windows editor/claude/terminal, restore allow claude and omp).
4. An agent running `wisp archive` gets "agents can't archive a task; ask the user" and exit status 1, as today.
5. Events recorded by the moved code are readable by today's `wisp explain` and `event.Find` (same columns, same JSON detail).

---

### Task 10: `domain-platform-config` reads and splits the file

**Files:**
- Create: `domain-platform-config/config/config.go`, `config_test.go`

**Interfaces:**
- Produces: `config.File` with `Load(path string) (*File, error)` (missing file → empty `File`, no error; bad TOML → today's decode error), `(*File).Decode(key string, v any) (defined bool, err error)` decoding one top-level key or table into `v`, `(*File).Undecoded() []string` returning keys nobody decoded, each formatted as today's `toml.Key.String()`, and `ExpandTilde(path, home string) string` (moved from today's `expandTilde`).

- [ ] Step 1: tests `TestLoadMissingFileIsEmpty`, `TestDecodeMarksKeysDecoded` (decode `windows` and `exec`, then `Undecoded()` lists only the rest), `TestUndecodedNestedKey` (`[repos.backend] stup = []` reports `repos.backend.stup` after `repos` is decoded into `map[string]struct{Setup []string}`), `TestExpandTilde`.
- [ ] Step 2: watch them fail.
- [ ] Step 3: implement with `toml.DecodeFile` into `map[string]toml.Primitive` plus `meta.PrimitiveDecode`; keep the `toml.MetaData` on `File` so `Undecoded` reflects every `Decode` call.
- [ ] Step 4: tests pass; commit `platform-config: read config.toml and hand out its sections`.

### Task 11: Each domain declares its section; legacy `config` assembles them

**Files:**
- Create: `domain-task/config/config.go` (`tasks_dir`, `[task]` with the `claude_settings` warning), `domain-worktree/config/config.go` (`default_base_ref`, `worktree_dir` as the old root migrate reads), `domain-repo/config/config.go` (top-level `setup` and `hooks`, `[repos]`, hook-name checks and old-name renames, `SetupFor`, `RepoHooks`), `domain-setup/config/config.go` (`exec`), `domain-session/config/config.go` (`windows` with its default), `domain-agent/config/config.go` (`[restore] allow` with its default). Tests beside each.
- Modify: `config/config.go` (`LoadFromPath` calls `platform config.Load`, then each domain's `Decode(f *config.File, home string) (Section, error)` in this order: task, worktree, repo, setup, session, agent; then prints the unknown-key warnings from `f.Undecoded()` in the order today's code prints them; then fills today's `Config` struct from the sections). `Config`, `Window`, `RepoConfig`, `Restore`, `Task` become type aliases of the domain types so callers compile unchanged.

**Interfaces:**
- Consumes: Task 10's `File`.
- Produces: per domain `config.Section` type and `Decode(f *pconfig.File, home string) (Section, error)`; the repo domain also `(Section) SetupFor(repo string) []string` and `(Section) RepoHooks(repo string) map[string][]string`.

- [ ] Step 1: move each part of `config/config_test.go` that tests one section into that domain's test file; keep in `config/config_test.go` only tests that load a whole file. All existing assertions stay.
- [ ] Step 2: add `TestWarningsOrderUnchanged`: a file with an unknown top-level key, an unknown repo key, an old hook name and `claude_settings`; capture stderr; assert it equals the exact text today's code prints (record it from `main` before changing code).
- [ ] Step 3: watch the new and moved tests fail to compile; implement.
- [ ] Step 4: `go test ./... -count=1`, deplint lint and diagram; commit `config: each domain owns its section`.

### Task 12: `domain-platform-events` owns the event log

**Files:**
- Create: `domain-platform-events/log/log.go`, package `log` (today's `event` package moved; importers alias it `eventlog`: `Actor`, `Event`, kind constants, `Record`, `RecordIn`, `Find`, `Execer`), tests moved with it.
- Modify: `event/event.go` becomes aliases and one-line wrappers so callers compile unchanged; root rules allow `event` → `domain-platform-events`.

- [ ] Step 1: `git mv` the code and tests; the moved package imports `store` only for `Stamp` and the `*store.Store` parameter: if deplint refuses `domain-platform-events` → `store`, move `Stamp` to `common/timefmt` and take `Execer`/a `Queryer` interface instead of `*store.Store` (the wrappers in `event/` keep the old signatures).
- [ ] Step 2: tests pass unchanged; deplint lint and diagram; commit `platform-events: move the event log`.

### Task 13: `domain-platform-policy` holds today's agent rules

**Files:**
- Create: `common/actor/actor.go` (`Kind` user|agent, `Actor{Kind, Task, Pane}`); `domain-platform-policy/policy/policy.go` with the embedded `policy.yaml` (the rules, as data); `domain-platform-policy/check/check.go` (the checker, importing `policy`); tests beside each.
- Modify: `command/actor.go` (`refuseAgent(what)` becomes a call to `policy.Check`), `archive.go`, `migrate.go`, `pick.go`, `rename.go`, `resume.go`, `remove.go` call sites pass `(resource, action)`; `event.Actor` becomes an alias of `actor.Actor`.

**Interfaces:**
- Produces: `check.Check(a actor.Actor, resource, action string) error` returning `nil` or an error whose text is today's `agents can't <what>; ask the user`; the YAML maps `resource/action` to `{deny: [agent], what: "<today's phrase>"}`.

- [ ] Step 1: `TestAgentDeniedTodaysRules` table: task/archive "archive a task", task/migrate "migrate tasks", picker/open "use the picker", task/rename "rename a task", task/resume "resume a task", worktree/force-remove "force a remove", task/remove "remove a whole task, or its last worktree" — agent → error with exact text, user → nil. `TestUnknownActionAllowed`.
- [ ] Step 2: fail; implement with `embed` + `gopkg.in/yaml.v3` (already a module dependency via deplint).
- [ ] Step 3: `refuseAgent` looks up its refusal through `check.Check`: change each call site to `refuseAgent(resource, action)`; `fatal` with the returned error's text, so output is unchanged.
- [ ] Step 4: full suite, deplint, golangci-lint; commit `platform-policy: today's agent rules as one policy file`.
