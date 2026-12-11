# wisp layered architecture: overnight build, 2026-12-10

Built from the approved design (`docs/design/2026-12-09-wisp-layered-architecture-design.md`), one stacked PR per stage. Nothing is merged or installed. Your `~/.local/bin/wisp`, `wisp.db`, `~/.claude/settings.json` and `~/.config/wisp` are untouched.

## The PRs, in merge order

Each PR is based on the one before it, and CI is green on every one.

| PR | Stage | What it does |
|---|---|---|
| [#11](https://github.com/yfarge/wisp/pull/11) | 1 | Empty domain, gateway, wire and client packages. `tools/deplint` with root and per-domain rules, a README and generated diagram per domain, and CI that fails on a stale diagram or a disallowed import. |
| [#12](https://github.com/yfarge/wisp/pull/12) | 2 | Every outside program (tmux, git, Claude, scripts, notifier, ps/lsof) runs from a `gateway/*` package; nothing else imports `os/exec`. |
| [#13](https://github.com/yfarge/wisp/pull/13) | 3a | Platform packages: config split by domain section, the event log, and the agent policy with today's rules. |
| [#14](https://github.com/yfarge/wisp/pull/14) | 3b | `domain-repo`, `domain-worktree` (with trash), the session/agent split of restore, and the Claude harness adapter. deplint now checks test imports too. |
| [#15](https://github.com/yfarge/wisp/pull/15) | 3c | The SQLite store becomes `gateway/sqlite`. Session records and setup runs move into their domains. |
| [#16](https://github.com/yfarge/wisp/pull/16) | 3d | Ids come from `common/qid`. Callers use the event log directly. `task` and `status` move into their domains, and each package's `doc.go` says what still has to split out. A refused rename provably records no event. |
| [#17](https://github.com/yfarge/wisp/pull/17) | 3f | `WISP_TASK_DISPLAY_ID` for scripts. `teardown` scripts replace the lifecycle hooks; `after-worktree-rename` stays. |

#11–#16 only move code: you should see no change. #17 does change behaviour, as the design decided:
- **Your per-task database keeps getting dropped and renamed.** Your `before-worktree-remove` still runs, now as teardown, and `after-worktree-rename` is unchanged.
- **wisp warns once per command until you move the key.** The warning reads `before-worktree-remove is now teardown; move it to teardown = [...] in [repos."…api"], beside setup`. Move that line into `[repos."<api>"]` as `teardown = ["~/.config/wisp/scripts/api-remove.sh"]`.

## Installing

1. Merge #11 to #17 in order. Each was reviewed as its own slice.
2. Install main's build as you did before.

The stages so far don't change the schema, so no backup or migration runs.

## What's left

- **3e, the schema split**: a draft plan at `docs/design/2026-12-10-wisp-stage-3e-schema-split-plan.md`. It migrates `wisp.db`, so by the design's rule it waits until this stack is installed. It also has two questions for you at the end. It covers:
  - pane, agent and conversation rows out of `status`;
  - worktree rows out of `task`;
  - `Qid` and display ids, and the first sqlc tables;
  - port blocks and sessions;
  - status keyed to the agent;
  - `WISP_TASK_QID`, which needs the `Qid` type.
- **Stage 3, the rest**: sub tasks and `wisp done`, which need schema columns, then `status/notify` and the notification channels.
- **Stages 4–8**: errors instead of exits, the composer, workflows, the daemon, and the picker on watch. I didn't start stage 4: it rewrites `command/` code that 3e moves out.
- **Yours, when you choose**: switch `lib.sh`'s `db_name` to `appdb_$WISP_TASK_DISPLAY_ID`. The design's `rename-databases.sh` and `wisp info` showing the database come with that switch, since neither can be tested without a real Postgres.

## Rulings I made

Each one is reversible. The full list, with costs, is in the ledgers under `.superpowers/sdd/*/progress.md` in the `ws` worktree.

- **deplint:** rule keys can be globs. Imports inside one non-domain unit are allowed. A domain may import any lower layer, as the design's text says, so `domain-session` may import `domain-repo`.
- **Test fixtures:** git test fixtures live in `gateway/git/gittest`, rather than exempting tests from the exec rule.
- **Restore rules:** agent restore rules live in `domain-agent/agent`, and the Claude adapter in `domain-agent/harness/claude`, both moved earlier than planned.
- **Moved whole:** `task` and `status` moved as they are, and their splits wait for 3e. Each `doc.go` and README says what still belongs elsewhere, including `Rename` and `Migrate` writing other domains' columns by SQL.
- **Teardown:**
  - `teardown` is a key beside `setup`, not a hook name.
  - A `teardown` key put under `.hooks` by mistake still runs, with a warning. Otherwise an in-place rename of your key would have silently stopped dropping databases.
  - Each config warning prints once per command.
- **Commit trailers** name the model that wrote each commit, Sonnet or Opus.
- **Bisect:** commit `2db0376` (in #16) fails `deplint lint` on its own; the next commit fixes it. Build and tests pass at every commit.

## Known gaps, parked

- Teardown output isn't logged per run yet. It becomes a workflow activity in the daemon stage.
- `Proc` should move to `gateway/process`, with the agent slice.
- Small cleanups are listed in each ledger: test nil checks, a long doc line, a duplicated reason switch in restore.
