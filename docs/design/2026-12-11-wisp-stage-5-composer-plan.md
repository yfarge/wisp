# wisp stage 5: the composer

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One composed view of a task, used by every UI. `view.Gather` makes every read, and `view.Assemble` turns them into `[]view.Item` with no I/O. `wisp list`, `wisp info` and the picker render those Items in-process. Each rule they show stays with the domain that owns it, and `Assemble` is its only caller for display. What you see stays the same, except where Decisions 9–14 say otherwise.

**Architecture:** Three PRs. Each is merged and installed before the next starts, and each leaves wisp working.
- **5a, the owners' reads and rules** (Tasks 94–98):
  - a golden file pins today's output of `list`, `info` and the picker;
  - each fact the UIs show gets a read in the domain that owns it: batched, keyed by ids, inside the caller's transaction;
  - the rules written in two places become one function in their owner: archived, old layout, the port block, the setup window, setup state and staleness, and urgency;
  - `task` stops reading `port_block`.

  Nothing you see changes.
- **5b, the composer, `list` and `info`** (Tasks 99–102):
  - `view` holds `Facts`, `Item`, `Assemble` and `Composer.Gather`;
  - `list` and `info` render Items.
- **5c, the picker** (Tasks 103–104):
  - the picker renders `view.Item`, and `pick.Load` and its copies of the rules go;
  - `agent.List` goes, and with it the second copy of the setup-window rule in SQL;
  - comments, READMEs, deplint, and a rehearsal on a copy of your database.

**Tech Stack:** Go 1.26, sqlc 1.31.1 through mise (`sqlc.slice` for batched reads), `modernc.org/sqlite`, Bubble Tea (the picker), the existing sandbox (`command/sandbox_test.go`: a private `-L` tmux server and git in a temp folder per test), `tools/deplint`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`:
- "Reading: one composer": `Facts`, `Gather`, `Assemble`, `Item`; rules stay with their owners; no partial gather; any cache inside `Gather`;
- "Getting there, in stages", item 5: "The composer (`view`), used by `list`, `info` and the picker in-process";
- "Domains and what each owns": `task` owns dormant and archived, `status` owns ranking ("moves here from the picker"), `setup` owns the port block and setup runs, `worktree` owns branch and last commit, `session` owns the tmux name;
- "Layers": "Only orchestration, and the read composer in it, bring those domains together";
- "Anti-goals": "a rule like 'dormant' ends up implemented in two places again";
- "Ids": each domain's typed id; a lower domain stores a higher one's id as a plain `qid.Qid`.

Research behind the composer: `docs/research/2026-12-10-read-composition-in-go.md` ("Recommendation", rules 1–6).

The previous plan is `2026-12-11-wisp-stage-4-errors-plan.md` (Tasks 77–93), whose shape this one follows. Task numbers continue from 94.

**Starts after:** 4d, merged. On 2026-12-11, `origin/main` was `c3adde7` (`Merge pull request #37 from yfarge/arch/4d-errors-background`). Measurements below are from that tree. Branches, each from `origin/main` after the previous one merges: `arch/5a-view-reads`, `arch/5b-view-composer`, `arch/5c-view-picker`. Paths are from the repo root. The repo has no `CLAUDE.md` or `AGENTS.md`.

## What was measured on `c3adde7`

### Who reads what

| Fact | `wisp list` (`command/list.go`) | `wisp info` (`command/info.go`) | the picker (`pick/data.go`, `command/pick.go`) |
|---|---|---|---|
| Tasks and worktrees | `task.List` | `lookupTarget`, then `t.Members` | `task.List`, then `task.All` for outcome, parent and done mark |
| Outcome line | `task.Abouts` (error ignored) | `t.Task.About` | `task.All` |
| Session running | `tmux.SessionExists(<task name>)`, one call per task (`:99`) | `tmux.SessionExists(<task name>)` (`:77`) | one `tmux list-windows -a` (`data.go:235`), keyed by `session.tmux_name`, read by raw SQL (`data.go:219`), falling back to the task name |
| Windows | no | `tmux.ListWindows(session, "#{window_index}:#{window_name}")` | window names from the same `list-windows -a` |
| Archived | every worktree archived (`:105`) | `allArchived(t.Members)` (`:164`) | every worktree archived (`data.go:259`) |
| Dormant | `task.Dormant(now, 30d, live, activity, zero)`, where activity folds in the last commit of each **unarchived** worktree, read only when the task isn't running; forced false when archived (`:107–119`) | not shown | `task.Dormant(now, 30d, live, activity, commit)`, commit over **every** worktree when not running (`rollUp`, `data.go:105`); not forced false, but only shown when not archived |
| Last commit | `pick.LastCommit` (cache, but a fresh process each run) | not read | `pick.LastCommit`, a package cache of 5 minutes (`data.go:121–150`) |
| Branch | `pick.Branch` (files) | `pick.Branch` | `pick.Branch` |
| Worktree gone | `!worktree.IsWorktree(path)` | `w.Missing \|\| !worktree.IsWorktree(path)` (`:148`) | `!worktree.IsWorktree(path)` |
| Old layout | `isOldLayout(cfg, w)` for any worktree | `refuseOldLayout(cfg, t)`: the target's worktrees only | not shown |
| Setup | not shown | `setupStateOf` (a `tmux` window check per worktree) and `setupruns.Stale` (`:151–157`) | the same two calls through `pickActions.setupState`, cached 3 s (`command/pick.go:117–132`), only for the rows drawn |
| Port block | not shown | `numberLine(t.Task.Number)`: `20000 + 10 × number` (`:190`) | not shown |
| Agents | the first agent's title only, by calling the whole `pick.Load` (`:73`) | `status.SessionPanes` (pane rows with a status and a tmux pane), in registration order, plus `agent.Get` per pane for its title (`:91–103`) | `agent.List` (`ListedPanes`), only for running tasks, sorted most urgent first (`data.go:265`) |
| Status roll-up and order | no | no | `Item.Status()`, `sortAgents`, `Sort`, and `rank` (`data.go:154`), a copy of `status.rank` |
| Sub tasks | no | `task.All`; parent's name and the direct sub tasks' names (`:113–134`); a failed read is printed and skipped | `ParentID`; `nest` indents a sub task under a running parent (`model.go:233`) |
| Done mark | no | `done  <reason> (marked Jan 2 15:04)` | `ready to remove: <reason> · <age>` |
| Outcome or title | `aboutCell`: the outcome, else `(<first agent's title>)`, else `-`, cut to 50 | the outcome only | `aboutOrFallback`: the outcome, else the first agent's title, dimmed |

`wisp prune` (`command/prune.go:101`) is a fourth reader. It calls the same `task.Dormant` per worktree with its own age, `tmux list-sessions` and `pick.LastCommit`. It isn't a UI, and stage 6 makes it a workflow, so it keeps its path; only its commit source moves (Task 95).

### Rules written in more than one place

| Rule | Copies | One home after this stage |
|---|---|---|
| A setup window's status is its newest run's (the `setup_pane` rule) | SQL in `domain-status`'s `Panes`, `PaneByID`, `PaneByTmuxPane`, `Waiting`, and in `domain-agent`'s `ListedPanes`. Both files say "change them together". | `domain-status`'s queries only. `ListedPanes` goes with `agent.List` (Task 104). |
| Whether a worktree's setup needs rerunning | the picker's hint: failed or stale, even while running (`pick/view.go:389`); `pickActions.Rerun`: not running, and failed or stale (`command/pick.go:304`); `setupFailed` (`command/setup.go:166`) | `runs.WantsRerun` (Task 96). `runs.NeedsRerun`, which resume and restore use and which ignores staleness on purpose, stays. |
| Where setup stands, and staleness | `runs.StateOf` and `runs.Stale` read the database, take a lock and hash files in one call | pure `runs.StateFrom` and `runs.StaleFrom`; `StateOf` and `Stale` become thin callers of them (Task 96) |
| Urgency order | `status.rank` and `pick.rank` | `status.Rank`, `status.Before` (Task 98) |
| Archived | `list.go:105`, `info.go:164`, `data.go:259` | `task.Archived` (Task 97) |
| The port block, `20000 + 10 × number` | `info.go:192`, `remove.go:563` (and `scripts/setup/lib.sh`, a script) | `ports.Block` (Task 96) |
| Liveness | `tmux.SessionExists(<task name>)` in list and info; `session.tmux_name` in the picker | `session.Running` keyed by the session's tmux name (Task 98) |
| Dormant's inputs | list skips archived worktrees' commits; the picker counts them | one gather (Decision 9) |
| Worktree gone | info also counts the `missing` flag import records | one rule (Decision 10) |

### Reads across owners marked "until the composer (stage 5)"

`grep -rn 'stage 5' lib pick command | grep -v internal/db` finds 33 lines, one of them in `latest_test.go`. Each read and what this plan does with it:

| Read | Who calls it | Here |
|---|---|---|
| `task`'s `TasksWithNumber` joins `port_block` | every `task` read; `info`, setup, remove | Replaced: `task` reads only `task`; the number comes from `ports` (Task 97) |
| `agent.List` (`ListedPanes`: pane, agent, conversation, status, setup_run) | the picker only | Deleted (Task 104) |
| `pick.Load`'s raw `SELECT id, tmux_name FROM session` | the picker | Deleted (Task 103) |
| `agent.Get` (`ConversationOfPane`) | `info`, restore, `status/notify`, `wisp pane` | `info` reads `conversation.Latest` instead. It stays for the rest: it joins two folders of `domain-agent` (the last row). |
| `status`'s `Panes`, `PaneByID`, `PaneByTmuxPane`, `Waiting`, `LatestRunOfPane`, `ClearEarlierRuns`, `PaneRegistered`, `InsertHistory`'s session name | hooks, the status line, `explain`, `jump`, migrate, setup | Stay (Decision 15). The composer reads panes through `status.Reporting`, a filter of `Panes`. |
| `agent`'s resume reads (`ResumeOfPane`, `RecordedResumes`, the session's resumes) join `pane` | restore, `wisp pane set-resume` | Stay (Decision 15) |
| `agent`'s `LastAgentOfConversation` and `ConversationOfPane`, `conversation`'s `TranscriptsOfTask` (agent and conversation); `snapshot`'s reads of `session` | hooks, restore, rename, migrate | Stay: each joins two folders of one domain, which the research allows (rule 6: "Keep SQL joins inside one domain"). Their comments say so instead of naming stage 5. |

### What tests pin today

- `command/testdata/exits.golden` (Task 77) pins `list` and `info` only on failure: `usage list`, `usage info`, `not found: task`, `not found: worktree`, `ws move fails: foreground`, and `usage pick`, `refused: pick`. No successful `list`, `info` or picker output is pinned.
- `command/list_test.go` (7 tests) calls `listTasks` and `printTable`; `command/info_test.go` (3) and `command/info_subtasks_test.go` (5) call `setupLine`, `numberLine`, `parentAndSubTaskRows` and `RunInfo`; `pick/data_test.go` (4), `pick/model_test.go` and `pick/view_test.go` build `pick.Item` by hand.

Task 94 pins successful output.

### The cost of a gather

The picker reloads every second. On `c3adde7` it runs one `tmux list-windows -a`, about 6 SQLite queries, `git log -1` per worktree of a task with no session (cached 5 minutes), and, for the selected task only, a `tmux` window check and a lockfile hash per worktree (cached 3 s). `wisp list` runs `tmux has-session` per task, `git log -1` per worktree of a task with no session, and then the whole `pick.Load` again for titles. `wisp info` runs no git.

## Decisions

1. **`Facts` holds what the database, tmux, git and the files said; `Item` holds only derived values.**
   - `Facts` keeps each domain's own types, keyed by its typed ids.
   - `Item` and its row types use only Go's built-in types, `time.Time` and `view`'s own row types, with JSON tags and no embedding. Stage 7 moves them into `wire` unchanged; a test (Task 99) keeps it so.
   - `Item` has no methods. Every derived value is a field `Assemble` fills, so no UI computes a rule.
2. **`Facts` differs from the design's sketch in two places, both because of how status is stored today:**
   - **Panes, not `Agents` and `Statuses`.** A status belongs to a pane's open agent or, for a setup window, to its newest setup run. `status.Placed`'s query is the one place that rule is written. `Gather` reads `status.Reporting` (placed panes with a status), each carrying its latest agent's id, and conversations by those ids. Re-keying status by agent waits for its readers to stop joining (Decision 15).
   - **`Setup` holds the reads, not the state.** `Facts.Setup[id]` is a `runs.Probe`: the latest run, the latest successful run, whether a process holds the setup lock, and the lockfiles' hashes now. `Assemble` calls `runs.StateFrom` and `runs.StaleFrom` on it, together with whether the setup window is open, which comes from `Facts.Running`.
3. **One read transaction, then tmux, git and the files.**
   - `Gather` makes every database read in one read-only transaction, so they see one moment.
   - Then it asks tmux once (`session.Running`).
   - Then git and the files: `worktree.LastCommit` for each worktree of a task whose session isn't running, `worktree.Branch`, `worktree.IsWorktree`, `task.InOldLayout`, and the setup lock and lockfile hashes where the rule reads them.
   - Git runs at most 8 at a time.
4. **No partial gather; failures outside the database read as today.**
   - Any database error fails `Gather`, and `list`, `info` and the picker show it (Decision 14).
   - tmux failing, which includes no server running, means nothing is running: what every UI does today.
   - git failing gives a zero last commit, a branch that can't be read gives `""`, and a lock that can't be opened counts as not held: all as today.
5. **The caches live in the `Composer`, with today's windows.**
   - Last commit times: 5 minutes, keyed by path, as `pick.LastCommit`.
   - The setup lock and lockfile hashes: 3 seconds, keyed by worktree, as `pickActions.setupState`. The runs themselves are read fresh every gather.
   - The picker keeps one `Composer` for its life. `list` and `info` make one per run, so they read fresh, as today.
6. **Every task gets an Item, and items come sorted as the picker sorts.**
   - A task with no worktree gets an Item with no repos. `list` and the picker skip those, as they skip them today; `info` shows them.
   - The order: archived last; then `status.Before` on attention and since; then name. `list` sorts by name for its table, as today.
7. **The session's tmux name decides liveness; the task's name is what commands take.**
   - `Item.Name` is the task's name, which `list` and `info` show and which the picker passes to `wisp resume`, `remove` and `archive`.
   - `Item.Session` is its session's tmux name, read from `session` (the task's name when it has no session row), which the picker switches to.
   - `wisp add`, `import`, `rename` and `migrate` write both names in one transaction, always equal. So nothing you see changes.
8. **No `Runs` yet; the seam is where stage 6 adds it.**
   - `Facts` has no `Runs` field and `Item` no `Run` field: nothing would fill them.
   - Stage 6 adds:
     - a read of unfinished and parked runs to `readDB`, the function that makes the transaction's reads;
     - `Facts.Runs map[task.ID]run.Run`;
     - `Item.Run *RunRow`, set in `assembleTask`.
   - `view`'s README names those three places under "Adding a fact". `domain-orchestration` may already import `domain-platform-workflow`.

**Visible changes.** Each one comes from a real inconsistency between two UIs, or from the design's rule against partial gathers. Each needs the owner's answer (see "Questions only the owner can answer").

9. **Dormant counts commits on every worktree of a task** (the picker's rule). Today `wisp list` skips commits on archived worktrees, so a task whose only recent commit is on an archived worktree, with another worktree unarchived, shows `☾ dormant` in `list` and not in the picker. After, neither shows it. *Needs the owner.*
10. **A worktree is gone when its folder has no `.git`** (the rule of `list`, the picker and `resume`). Today `wisp info` also says `worktree missing` when `wisp import` recorded the worktree as missing, even after its folder came back. After, `info` follows the folder. *Needs the owner.*
11. **`wisp info` lists agents most urgent first**, as the picker does, instead of in the order their panes were registered. *Needs the owner.*
12. **`wisp info` lists agents only while the task's session is running**, as the picker does. Today it also lists pane rows left with a status after tmux died. *Needs the owner.*
13. **One rule for "this worktree's setup wants rerunning"**: it failed, died or went stale, and isn't running (`runs.WantsRerun`, today's `Rerun` action rule). Today the picker's key line offers `s rerun setup` for a stale worktree while its setup is running, and `s` then reruns nothing new. After, the key line doesn't offer it then. *Needs the owner.*
14. **No partial gather** (the design's rule). Today, when the database fails part-way:
    - `wisp info` prints `wisp: reading sub tasks: …` and goes on without the parent and sub task rows;
    - `wisp list` drops outcomes or titles it couldn't read.

    After, both fail with the error, exit 1. Only a failing database reaches this. *Needs the owner.*

**Scope.**

15. **The composer replaces only the cross-owner reads the three UIs use.** It removes `agent.List`, `pick.Load`'s raw SQL, `task`'s join of `port_block` and `info`'s per-pane `agent.Get`.
    - The joins in `status`, which hooks, the status line, `explain`, `jump`, migrate and setup call, stay.
    - `agent`'s resume reads, which join `pane` for restore, stay.
    - Hooks need one pane at a time, fast; the status line needs a queue. Neither is an Item.
    - Their comments stop naming stage 5 and say "until stage 7", when the daemon's handlers replace each caller (Question 7).
16. **`info` gathers everything.**
    - "There is no partial gather" applies to `info` too: it runs the same `Gather` as `list`, then shows one Item.
    - So `info` pays for the whole `Gather` whatever its target: `git log -1` for every stopped task's worktrees (8 at a time), lockfile hashing (about 3–5 ms), and one `tmux list-windows`.
    - Measured by Task 104 on a copy of your database (medians): `info` went from about 15 ms to 29–38 ms; `list --all` went from 63–146 ms down to 29–38 ms.
17. **`list --json` keeps its shape.** It prints `name`, `folder`, `about`, `repos` (`repo`, `path`, `branch`, `missing`), `archived`, `live` and `dormant`, built from Items. `Item`'s own JSON is for `wire` in stage 7.
18. **No migration.** Only new queries. Rolling back a PR means installing the previous build.

## Global Constraints

- **No user-visible change except Decisions 9–14.** Everything else prints the same, byte for byte, with the same exit code.
  - `command/testdata/reads.golden` (Task 94) is written once, by the `c3adde7` build.
  - It changes only in Tasks 101 (Decision 9), 102 (Decisions 10–12) and 103 (Decision 13). Each of those commits changes only the cases its Decisions name, and its message names them.
  - `command/testdata/exits.golden` doesn't change at all.
- **Rules keep one home.** Once a task moves a rule, nothing outside its owner re-implements it; display code calls it only through `Assemble`.
- **Each domain's batched reads:**
  - take a `sqlite.Tx`, so `Gather` runs them in its transaction;
  - take ids and return maps;
  - read only their own folder's tables, except where Decision 15 keeps a join.
- **deplint:**
  - root `command` gains `domain-orchestration` (Task 101);
  - root `pick` becomes `[domain-orchestration, domain-status]` (Task 104);
  - `lib/common/paths` is new, under `common/*`.

  Run `go run ./tools/deplint diagram` and commit the regenerated `DEPENDENCIES.md` and READMEs.
- **These pass at every commit:**
  - `go run ./tools/deplint lint`, and `diagram` with no tracked change beyond what a task regenerates;
  - `env -u TMUX -u TMUX_PANE -u CLAUDECODE go test ./... -count=1`;
  - `GOOS=linux go vet ./...`;
  - `mise exec golangci-lint@2.15.0 -- golangci-lint run ./...`;
  - `mise exec sqlc@1.31.1 -- sqlc diff`. After a query change, run `mise exec sqlc@1.31.1 -- sqlc generate` and commit `internal/db`. Never hand-edit it.
- **SQL:** every `sqlc.arg` comes before any `sqlc.slice` (README, "SQL and sqlc"). A new copy of the latest-agent subquery joins `TestEveryLatestAgentSubqueryIsTheSame`'s list.
- **Tests:**
  - TDD: each task's tests come first and fail. A test that doesn't compile yet counts as failing.
  - `Assemble` is tested with tables and no I/O. Each new batched read gets one test against SQLite in `t.TempDir()`.
  - tmux runs only on the sandbox's `-L` servers: `TestMain` points `WISP_TMUX_SOCKET` at an empty folder.
- **The real machine:**
  - Never touch `~/.local/state/wisp`, `~/.config/wisp`, `~/.claude` or `~/.local/bin/wisp`, except reading the database with `sqlite3 -readonly`.
  - Real-data checks run on a copy made with `sqlite3 -readonly ~/.local/state/wisp/wisp.db ".backup <scratch>/real.db"` in the scratchpad, and only `wisp list` and `wisp info` run against it.
  - Never signal a process you didn't start, and never by pattern. Never run tmux against the default server.
- **Docs:** each touched domain's `README.md` and `doc.go` say what changed, in present tense. `lib/domain-orchestration/README.md` gains the `view` section (Task 104).

## Review Focus

1. **Byte-identical output outside Decisions 9–14.**
   - `git log -p -- command/testdata/reads.golden` shows Task 94's commit, then only the hunks Tasks 101–103 name.
   - `exits.golden` has no commit in this stage. (All tasks)
2. **The picker's refresh stays cheap.** Gathering every second must not hash lockfiles or run git for every worktree each time.
   - `TestSetupReadsAreCachedForThreeSeconds` and `TestCommitTimesAreCachedForFiveMinutes` pin it.
   - Task 104 times `Gather` on a copy of your database. (Tasks 100, 104)
3. **No tmux server, or a session that ends between reads.** Items show as not running, with no agents, and no error. (`TestGatherWithNoTmuxServerShowsNothingRunning`, Task 100)
4. **Facts that name a task with no row.** A pane, port block or member whose task is gone is ignored, never a panic or an empty Item. So is a parent id that names no task, or a cycle in parent ids. (`TestAssembleIgnoresFactsOfUnknownTasks`, `TestSubTasksAreDirectAndNamed`, Task 99)
5. **A failing database fails the whole read.** `list` and `info` exit 1 with `wisp: <error>`; the picker keeps its rows and shows `reload: <error>`, as today. (`TestGatherFailsWhenTheDatabaseFails`, Task 100; `TestInfoFailsWhenTheDatabaseFails`, Task 102)

---

## 5a: the owners' reads and rules (PR `arch/5a-view-reads`)

### Task 94: Pin today's output of `list`, `info` and the picker

**Files:**
- Create: `command/reads_e2e_test.go`, `command/testdata/reads.golden`
- Modify: `command/pick.go`: `newPicker` is pulled out of `RunPick`, with no change in behaviour

**Interfaces:**
- Produces:
  ```go
  // newPicker builds the picker RunPick runs: its loader, setup states and
  // actions. now is the clock it draws ages with.
  func newPicker(st *sqlite.Store, serve bool, now func() time.Time) (*pick.Model, *pickActions)
  var updateReads = flag.Bool("update-reads", false, "write testdata/reads.golden from this build: once in Task 94, then only in a Decision's commit")
  ```
- **The fixture.** `readSandbox(t)` is `newSandbox(t, "")` with repos `backend` and `frontend` and `TZ=UTC` in its environment. `fixNow` is `time.Now().Truncate(time.Minute)`, taken when the fixture starts. Every time below is set by `s.sql` or by an empty commit with `GIT_COMMITTER_DATE`, so ages and dates never depend on when the test runs.

  | Task | Made by | State |
  |---|---|---|
  | `P` | `wisp add P`, then `--repos frontend` | running; outcome line `ship the importer`; port number 3; panes registered in this order: `%90` claude `working` since `fixNow-5m`, `%91` claude `needs_you` (`approval`) since `fixNow-20m` with conversation name `fix the parser` and a recap, `%92` the `backend:setup` window; backend's setup succeeded, frontend's failed (exit 2) |
  | `Q` | `wisp add Q`, `parent_id` = `P` | running; no outcome; done mark `merged` at a fixed time; `%93` claude `done` since `fixNow-1h`, conversation name `write the tests` |
  | `S` | `wisp add S` | running; one repo; the `backend:setup` window open, its latest run unfinished, an earlier run succeeded with hashes unlike today's (running and stale: Decision 13) |
  | `R` | `wisp add R`, stopped | activity and HEAD commit `fixNow-2d`; a leftover pane row `%94` with status `done` (Decision 12) |
  | `D` | `wisp add D`, stopped | activity and HEAD commit `fixNow-40d`: dormant |
  | `M` | `wisp add M` with both repos, stopped | backend archived through SQL with HEAD commit `fixNow-1d`; frontend's commit and activity `fixNow-40d` (Decision 9) |
  | `A` | `wisp add A`, `wisp archive A` | archived |
  | `G` | `wisp add G`, stopped, folder deleted | worktree gone |
  | `I` | `wisp add I`, stopped | worktree `missing = 1` through SQL, folder present (Decision 10) |
  | `backend/old` | inserted as `tasktest.MustAddOldLayout` does, through `s.sql` | old layout record |

  Every worktree's `created_at` is set to `2026-11-01T10:00:00Z`.
- **The cases.** Each output is recorded in the format of `exits.golden` (`=== <name>`, the command, `exit <code>`, `--- stdout`, `--- stderr`), with `$HOME` and `$WISP` substituted:
  - `list`, `list --all`, `list --json`, `list --all --json`;
  - `info <t>` for each task above, `info P/backend`, `info P/frontend`;
  - `picker`: frames from `newPicker(st, false, func() time.Time { return fixNow })`, run in-process with `WISP_TMUX_SOCKET`, `HOME` and `XDG_STATE_HOME` set to the sandbox's through `t.Setenv`, at 160×50:
    - the first frame;
    - after `.` (show all);
    - with each item selected in turn (`down`), the detail pane and key line included.

    Each frame is a case named `picker: <what>`.

- [ ] **Step 1: Write the test.** `TestReadsMatchTheGoldenFile` builds the fixture, runs every case, renders the file and compares it with `testdata/reads.golden`. On a mismatch it prints a diff of the first differing case. With `-update-reads` it writes the file.
- [ ] **Step 2:** Run `go test ./command -run TestReadsMatchTheGoldenFile -count=1`. Expected: FAIL (`testdata/reads.golden: no such file`).
- [ ] **Step 3:** On `c3adde7` plus only this task's test and `newPicker`, run it with `-update-reads`. Read the whole file. Check that each row's state above shows: `D` dormant, `M` dormant in `list` and not in the picker, `I`'s `worktree missing` in `info`, `R`'s leftover agent in `info`, `S`'s key line offering `s rerun setup`, and `info P` listing agents in pane order. If one doesn't, change the fixture, not the expectation.
- [ ] **Step 4:** Run it twice more without the flag. Expected: PASS both times. Then run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `test: pin list, info and the picker's output`.

### Task 95: `worktree` owns branch and last commit; common path helpers

**Files:**
- Create: `lib/common/paths/paths.go`, `paths_test.go`
- Modify:
  - `lib/domain-worktree/worktree/worktree.go`: `Branch`, `LastCommit`;
  - `pick/data.go`: `Branch` goes; `LastCommit` becomes the unexported `lastCommit`, its cache wrapped around `worktree.LastCommit`;
  - `command/list.go`, `info.go`, `rename.go`, `remove.go`, `prune.go`: call `worktree.Branch` and `worktree.LastCommit`;
  - `command/*.go`: `realPath` and `insideDir` go, and their callers use `paths`.
- Test: `lib/domain-worktree/worktree/worktree_test.go`; `pick/data_test.go` (`TestBranchReadsAWorktreeWithARelativeGitdir` moves to `worktree`)

**Interfaces:**
- Produces:
  ```go
  // package worktree
  // Branch reads a worktree's current branch from its files, without git:
  // "" when it can't, the commit's first 8 characters on a detached HEAD.
  func Branch(path string) string
  // LastCommit is when a worktree's HEAD was committed; zero when unknown.
  // It runs git each time; callers that ask often cache it.
  func LastCommit(path string) time.Time

  // package paths: file paths, no business meaning.
  // Real is p with symlinks resolved as far as it exists: a missing path
  // is judged by the folder it was in.
  func Real(p string) string
  // Inside reports whether path is strictly inside root.
  func Inside(path, root string) bool
  ```

- [ ] **Step 1: Write the failing tests:**
  - `TestBranchReadsAWorktreeWithARelativeGitdir`, moved;
  - `TestBranchOfADetachedHeadIsItsCommit`;
  - `TestLastCommitIsHEADsCommitterDate`: a temp repo with an empty commit dated `2026-01-02T03:04:05Z` gives that time;
  - `TestLastCommitOfAFolderThatIsntARepoIsZero`;
  - `TestRealResolvesWhatExists`;
  - `TestInsideIsStrict`: a root isn't inside itself, and `/a/bc` isn't inside `/a/b`.
- [ ] **Step 2:** Run `go test ./lib/domain-worktree/... ./lib/common/paths -count=1`. Expected: FAIL.
- [ ] **Step 3:** Move the code. The bodies are today's; `git.LastCommitUnix` stays the git call.
- [ ] **Step 4:** Run the full suite (both golden files unchanged), deplint and lint. Expected: PASS. `grep -rn 'pick\.Branch\|pick\.LastCommit\|realPath(\|insideDir(' --include='*.go' .` prints nothing.
- [ ] **Step 5:** Commit: `worktree: owns branch and last commit; paths holds Real and Inside`.

### Task 96: `setup` owns the port block, the setup window and where setup stands

**Files:**
- Modify:
  - `lib/domain-setup/ports/ports.go`, `queries.sql`: `Numbers`, `Number`, `Block`;
  - `lib/domain-setup/runs/runs.go`, `queries.sql`: `LatestFor`, `LatestSuccessFor`, `Probe`, `Locked`, `StateFrom`, `StaleFrom`, `WantsRerun`, `WindowName`; `StateOf` and `Stale` call the pure ones;
  - `command/task.go` (`setupWindowName` calls `runs.WindowName`), `command/info.go` (`numberLine` calls `ports.Block`), `command/remove.go` (`stopListeners` calls `ports.Block`), `command/setup.go` (`setupFailed` goes; callers use `runs.WantsRerun` or `state == Failed || state == Died` where they mean only failure), `command/pick.go` (`Rerun`'s `needs` calls `runs.WantsRerun`)
- Test: `lib/domain-setup/ports/ports_test.go`, `lib/domain-setup/runs/runs_test.go`

**Interfaces:**
- Produces:
  ```go
  // package ports
  func Numbers(q sqlite.Tx) (map[qid.Qid]int, error)        // every task's number, by task id
  func Number(q sqlite.Tx, taskID qid.Qid) (int, error)     // 0 when it has none
  // Block is a number's 10 ports: 20000 + 10 × number, and the 9 after it.
  func Block(n int) (first, last int)

  // package runs
  func LatestFor(q sqlite.Tx, ids []worktree.ID) (map[worktree.ID]Run, error)        // each worktree's newest run
  func LatestSuccessFor(q sqlite.Tx, ids []worktree.ID) (map[worktree.ID]Run, error) // each one's newest successful run
  // Probe is what's read to say where a worktree's setup stands.
  type Probe struct {
      Latest, LastSuccess *Run
      Locked bool              // a process holds the setup lock; read only when Latest isn't finished
      Hashes map[string]string // the lockfiles' hashes now; read only when LastSuccess != nil
  }
  func Locked(st *sqlite.Store, id worktree.ID) bool // today's running()
  // StateFrom is where setup stands: NotRun with no run; Succeeded or Failed
  // once finished; Running while locked or its window is open; else Died.
  func StateFrom(latest *Run, locked, windowOpen bool) State
  // StaleFrom reports whether a lockfile changed since the last success.
  func StaleFrom(lastSuccess *Run, hashesNow map[string]string) bool
  // WantsRerun reports whether you'd rerun a worktree's setup: it failed,
  // died or went stale, and isn't running.
  func WantsRerun(s State, stale bool) bool
  // WindowName is the window a worktree's setup runs in: "<repo>:setup" in
  // a task, "setup" for a record from the old layout.
  func WindowName(repoName string, inTask bool) string
  ```
- Queries:
  - `PortBlockNumbers`;
  - `LatestRuns` and `LatestSuccessfulRuns`, each `WHERE worktree_id IN (sqlc.slice(ids))` keeping the newest by `id` per worktree, as `LatestRun` orders.

- [ ] **Step 1: Write the failing tests:**
  - `TestBlockIsTwentyThousandPlusTenTimesTheNumber`: `Block(3)` is `20030, 20039`.
  - `TestNumbersReadsEveryBlock`: two tasks given numbers through `Take`, one without; the map has the two.
  - `TestLatestForKeepsEachWorktreesNewestRun`: three runs for one worktree, one for another, none for a third; the newest by id per worktree, the third absent. The same for `LatestSuccessFor`.
  - `TestStateFrom`, a table:

    | latest | locked | windowOpen | State |
    |---|---|---|---|
    | nil | any | any | NotRun |
    | finished, exit 0 | any | any | Succeeded |
    | finished, exit 2 | any | any | Failed |
    | unfinished | true | false | Running |
    | unfinished | false | true | Running |
    | unfinished | false | false | Died |
  - `TestStaleFrom`: nil success → false; same hashes → false; a changed hash, an extra file or a missing one → true.
  - `TestWantsRerun`: true for Failed, Died, and Succeeded with stale; false for Running with stale, Succeeded and not stale, and NotRun.
  - `TestWindowName`: `("backend", true)` → `backend:setup`; `("backend", false)` → `setup`.
  - `TestStateOfStillMatches`: `StateOf` and `Stale` give what they gave before, on the existing `runs_test.go` fixtures.
- [ ] **Step 2:** Run `go test ./lib/domain-setup/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement, then regenerate sqlc.
- [ ] **Step 4:** Run the full suite (both golden files unchanged), deplint, lint and `sqlc diff`. Expected: PASS. `grep -rn '20000' --include='*.go' . | grep -v _test` prints only `ports.go`.
- [ ] **Step 5:** Commit: `setup: owns the port block, the setup window and where setup stands`.

### Task 97: `task` reads only its own table, and owns archived and the old layout

**Files:**
- Modify:
  - `lib/domain-task/task/queries.sql`: `TasksWithNumber` becomes `Tasks`, with no `port_block` join;
  - `lib/domain-task/task/lookup.go`, `task.go`, `codec.go`: `Task.Number` and `Worktree.Number` go; `Archived`, `InOldLayout`;
  - `command/setup.go`: `setupEnv` and `sessionEnv` take the number; `beginSetupRun` keeps the number `Begin` gave;
  - `command/remove.go`: reads `ports.Number` before freeing the block;
  - `command/restore.go`, `resume.go`: pass `ports.Number` to `sessionEnv`;
  - `command/info.go`: `ports.Number` for its number row, until Task 102;
  - `command/target.go`: `isOldLayout` calls `task.InOldLayout`;
  - `command/info.go`, `list.go`: `allArchived` goes, and callers use `task.Archived`.
- Test: `lib/domain-task/task/task_test.go`, `command/info_test.go`, `command/setup_test.go`

**Interfaces:**
- Produces:
  ```go
  // package task
  // Archived reports whether a task is archived: it has worktrees and every
  // one is.
  func Archived(ws []worktree.Worktree) bool
  // InOldLayout reports whether a worktree at path is in the old layout:
  // outside tasksDir, both judged by paths.Real. A worktree with no path is.
  func InOldLayout(tasksDir, path string) bool
  // package command
  func setupEnv(cfg *config.Config, w *task.Worktree, number int) scripts.Env
  func sessionEnv(number int) map[string]string // nil for 0
  ```

- [ ] **Step 1: Write the failing tests:**
  - `TestArchivedNeedsEveryWorktree`: none → false; one archived of two → false; both → true.
  - `TestInOldLayout`: inside → false; outside → true; `""` → true; a symlinked tasks folder → false.
  - `TestTasksDontReadPortBlocks`: a task with a port block reads the same as one without, and `task.Task` has no `Number` field (a compile-time check through a struct literal with every field named).
  - `TestSetupStillGetsItsNumber` (`setup_test.go`): after `beginSetupRun`, `setupEnv(cfg, w, n).Number` is the number `ports.Number` reads.
  - `info_test.go`: `TestATaskWhoseSetupNeverRanHasNoNumber` reads through `ports.Number`.
- [ ] **Step 2:** Run `go test ./lib/domain-task/... ./command -run 'Archived|OldLayout|PortBlocks|GetsItsNumber|Number' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement, and regenerate sqlc. The compiler names every reader of `Number`.
- [ ] **Step 4:** Run the full suite (both golden files unchanged), deplint, lint and `sqlc diff`. Expected: PASS, with every setup e2e test unchanged, since they pin `WISP_NUMBER`. `grep -rn 'port_block' lib/domain-task` prints nothing.
- [ ] **Step 5:** Commit: `task: reads only its own table; owns archived and the old layout`.

### Task 98: `status` owns the urgency order; batched reads for panes, sessions and conversations

**Files:**
- Modify:
  - `lib/domain-status/status/status.go`: `Rank`, `Before`; `Reporting`; `Pane.AgentID`;
  - `lib/domain-status/status/queries.sql`: `Panes`, `PaneByID` and `PaneByTmuxPane` also select `a.id AS agent_id`;
  - `lib/domain-session/session/session.go`: `AllIn`, `Running`, `Window`;
  - `lib/domain-agent/conversation/conversation.go`, `queries.sql`: `Latest`;
  - `pick/data.go`: `rank` goes, and `sortAgents`, `Sort` and `nextWaiting` call `status.Rank` and `status.Before`.
- Test: `lib/domain-status/status/status_test.go`, `lib/domain-session/session/session_test.go`, `lib/domain-agent/conversation/conversation_test.go`, `pick/model_test.go` (unchanged; it pins the order)

**Interfaces:**
- Produces:
  ```go
  // package status
  // Rank is a status's place in the urgency order: needs you 0, done 1,
  // working 2, idle 3, none 4.
  func Rank(s Status) int
  // Before reports whether a status that began at aSince comes before one
  // that began at bSince: the more urgent first; for two of the same, the
  // longest waiting first for needs you, the most recent first otherwise.
  func Before(a Status, aSince time.Time, b Status, bSince time.Time) bool
  // Reporting lists the placed panes that have a status, in the order they
  // were registered: Panes with both of its filters.
  func Reporting(q sqlite.Tx) ([]*Pane, error)
  // Pane gains:
  AgentID agent.ID // its latest agent's; "" for a setup window

  // package session
  func AllIn(q sqlite.Tx) ([]Session, error)
  type Window struct {
      ID    string // @N
      Index int
      Name  string
  }
  // Running is every running tmux session's windows in order, by session
  // name: one tmux call. No server running gives an empty map and no error.
  func Running() (map[string][]Window, error)

  // package conversation
  // Latest is each agent's newest conversation, ordered as
  // ConversationOfPane orders them: started_at, then rowid.
  func Latest(q sqlite.Tx, ids []agent.ID) (map[agent.ID]agent.Info, error)
  ```
- `status.rank` and `MostUrgent` use `Rank`. `Queue`'s sort uses `Rank`.

- [ ] **Step 1: Write the failing tests:**
  - `TestRankOrdersByUrgency`.
  - `TestBefore`, a table:
    - needs you before done;
    - two needs you: the older first;
    - two working: the newer first;
    - equal status and time: false both ways.
  - `TestReportingSkipsUnplacedAndSilentPanes`: of four panes (placed with status, placed without, unplaced with, a setup window with its run's status), the first and the last, in registration order. The setup window's `AgentID` is `""`.
  - `TestPaneCarriesItsLatestAgent`: an open agent's id; after it ends, still its id.
  - `TestRunningListsWindowsInOrder`: on a sandbox tmux server with session `a` (windows 0 `x`, 1 `y`) and `b`, `Running()` has both sessions and `a`'s windows in index order.
  - `TestRunningWithNoServerIsEmpty`: `WISP_TMUX_SOCKET` names a folder with no server; an empty map, nil error.
  - `TestLatestConversationPerAgent`: two conversations for one agent (the newer by `started_at` wins), one for another, none for a third.
- [ ] **Step 2:** Run `go test ./lib/domain-status/... ./lib/domain-session/... ./lib/domain-agent/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement, and regenerate sqlc. `domain-status`'s queries keep their one copy of the `setup_pane` rule.
- [ ] **Step 4:** Run the full suite (both golden files unchanged), deplint, lint and `sqlc diff`. Expected: PASS. `grep -n 'func rank' pick/data.go` prints nothing.
- [ ] **Step 5:** Commit: `status owns the urgency order; batched reads of panes, sessions and conversations`. The PR body says:
  - nothing you see changes, and `reads.golden` is unchanged since Task 94;
  - there's no migration, so rolling back is installing the previous build.

**5a is merged and installed before 5b starts.**

---

## 5b: the composer, `list` and `info` (PR `arch/5b-view-composer`)

### Task 99: `view.Item` and `view.Assemble`

**Files:**
- Create: `lib/domain-orchestration/view/facts.go` (`Facts`), `item.go` (`Item` and its rows), `assemble.go`, `assemble_test.go`, `item_test.go`
- Modify: `lib/domain-orchestration/view/doc.go`

**Interfaces:**
- Produces:
  ```go
  // Facts is everything a UI's rows are made from, read by Gather.
  type Facts struct {
      Tasks         map[task.ID]task.Task
      Members       map[task.ID][]worktree.ID
      Worktrees     map[worktree.ID]worktree.Worktree
      OnDisk        map[worktree.ID]bool      // worktree.IsWorktree
      OldLayout     map[worktree.ID]bool      // task.InOldLayout
      Branches      map[worktree.ID]string
      LastCommit    map[worktree.ID]time.Time // only for tasks whose session isn't running
      Sessions      map[task.ID]session.Session
      Running       map[string][]session.Window // by tmux name
      Ports         map[task.ID]int
      Setup         map[worktree.ID]runs.Probe
      Panes         map[task.ID][]*status.Pane  // status.Reporting, by the pane's session id
      Conversations map[agent.ID]agent.Info
  }

  // Item is one task as every UI shows it. Plain types only (Decision 1).
  type Item struct {
      ID          string      `json:"id"`        // the task's qid
      Name        string      `json:"name"`
      Session     string      `json:"session"`   // its tmux session's name (Decision 7)
      Folder      string      `json:"folder"`
      Outcome     string      `json:"outcome"`   // the outcome line as stored
      Line        string      `json:"line"`      // Outcome, else the first agent's conversation name
      LineIsTitle bool        `json:"line_is_title"`
      ParentID    string      `json:"parent_id,omitempty"`
      Parent      string      `json:"parent,omitempty"` // its parent's name, "" when none or gone
      SubTasks    []string    `json:"sub_tasks"`        // direct sub tasks' names, sorted
      DoneReason  string      `json:"done_reason,omitempty"`
      DoneAt      time.Time   `json:"done_at,omitzero"`
      Live        bool        `json:"live"`
      Archived    bool        `json:"archived"`
      Dormant     bool        `json:"dormant"`
      Gone        bool        `json:"gone"`      // a worktree's folder is gone
      OldLayout   bool        `json:"old_layout"`
      Attention   string      `json:"attention"` // "" with no session or archived; else idle, working, done or needs_you
      Urgency     int         `json:"urgency"`   // status.Rank(Attention)
      Since       time.Time   `json:"since"`
      Number      int         `json:"number"`    // 0 until the first setup
      PortFirst   int         `json:"port_first"`
      PortLast    int         `json:"port_last"`
      Windows     []WindowRow `json:"windows"`   // while running, in order
      Repos       []RepoRow   `json:"repos"`     // by repo, then name
      Agents      []AgentRow  `json:"agents"`    // while running; most urgent first
  }
  type WindowRow struct{ Index int; Name string }        // with JSON tags
  type RepoRow struct {
      ID, Repo, RepoURL, Name, Address, Path, Branch string
      Created          time.Time
      Archived, Gone, OldLayout bool
      Setup            SetupRow
  }
  type SetupRow struct {
      State                   string    // runs.State's String(): not run, succeeded, running, failed, died
      Running, Failed, Stale  bool      // Failed covers died
      Rerun                   bool      // runs.WantsRerun
      StartedAt, FinishedAt   time.Time // of the latest run; zero when none or unfinished
      ExitCode                int
      Log                     string
  }
  type AgentRow struct {
      Pane, TmuxPane, Window, Harness string // Window is its name; Harness "setup" for a setup window
      Status, Reason                  string
      Since                           time.Time
      Title, Recap                    string
      RecapAt                         time.Time
      LastPrompt, LastReply           string
  }

  // Assemble makes an Item per task, sorted (Decision 6). It does no I/O.
  func Assemble(f Facts, now time.Time) []Item
  func assembleTask(f Facts, id task.ID, now time.Time) Item // stage 6 sets Item.Run here
  ```
- How each field is derived. These are the only places the rules are called for display:

  | Field | From |
  |---|---|
  | `Live` | the session's tmux name (or the task's name, with no session row) is a key of `Running` |
  | `Archived` | `task.Archived` |
  | `Dormant` | `!Archived && task.Dormant(now, task.DormantAfter, Live, newest LastActivity, newest LastCommit)` over every worktree (Decision 9) |
  | `Gone` / `RepoRow.Gone` | `!OnDisk` (Decision 10) |
  | `Agents` | `Panes[id]` when `Live`, sorted stably by `status.Before`; `Window` named from `Running`, else its id; title and the rest from `Conversations[AgentID]` (Decisions 11, 12) |
  | `Attention`, `Urgency` | `""` when not `Live` or `Archived`; `idle` with no agents; else `status.MostUrgent` of theirs. `Urgency` is `status.Rank` |
  | `Since` | the first agent's `Since` when set; else the newest of activity and commit; else the newest worktree's `Created` |
  | `Line`, `LineIsTitle` | `Outcome`; else the first agent's `Title` |
  | `Parent`, `SubTasks` | `Tasks[ParentID].Name`; `subtasks.Children` on the parents read from `Tasks` |
  | `Number`, `PortFirst`, `PortLast` | `Ports[id]`, `ports.Block` |
  | `RepoRow.Setup` | `runs.StateFrom(Latest, Locked, window open)` with the window from `runs.WindowName`; `runs.StaleFrom`; `runs.WantsRerun` (Decision 13) |

- [ ] **Step 1: Write the failing tests.** Each is a table over hand-built `Facts`:
  - `TestDormant`:
    - running → false;
    - stopped, 31 days untouched → true;
    - a commit 1 day old → false;
    - archived → false;
    - nothing known → false;
    - one archived worktree with a 1-day-old commit beside one untouched for 40 days → false (Decision 9).
  - `TestAWorktreeIsGoneWhenItsFolderHasNoGit`: `OnDisk` false → `Gone`; `Missing` recorded but `OnDisk` true → not `Gone` (Decision 10).
  - `TestAgentsAreMostUrgentFirst`: panes registered working, needs you (older), needs you (newer), done → needs you older, needs you newer, done, working (Decision 11).
  - `TestAStoppedTaskHasNoAgents`: `Panes` has rows but the session isn't in `Running` → no `Agents`, `Attention` `""` (Decision 12).
  - `TestAttention`: archived → `""`; not running → `""`; running with no agents → `idle`; agents done and working → `done`, `Urgency` 1.
  - `TestSince`, `TestLineIsTheOutcomeElseTheFirstAgentsTitle`.
  - `TestItemsSortLikeThePicker`: archived last; needs you before done; two needs you, older first; two working, newer first; ties by name.
  - `TestSetupRow`:
    - no run → `not run`;
    - succeeded with changed hashes → `Stale`, `Rerun`;
    - failed → `Failed`, `Rerun`, exit code and log;
    - unfinished with the `backend:setup` window running → `Running`, not `Rerun` even when stale (Decision 13);
    - unfinished, locked → `Running`;
    - unfinished, neither → `died`, `Failed`.
  - `TestPorts`: 3 → 20030–20039; none → 0s.
  - `TestSubTasksAreDirectAndNamed`:
    - direct children only, sorted by name;
    - a parent id naming no task gives `Parent` `""`;
    - a cycle (`a`'s parent `b`, `b`'s `a`) gives each the other as parent and sub task, and returns.
  - `TestSessionNameFallsBackToTheTaskName`.
  - `TestWindowsAndAgentWindowNames`.
  - `TestOldLayoutPerRepoAndPerTask`.
  - `TestEveryTaskHasAnItem`, including one with no worktrees.
  - `TestAssembleIgnoresFactsOfUnknownTasks`: panes, ports and members keyed by a task id with no row add nothing.
  - `TestAssembleIsDeterministic`: the same `Facts` 20 times gives equal results (`reflect.DeepEqual`).
  - `TestItemCarriesNoDomainTypes` (`item_test.go`): walk `Item`'s type with `reflect`. Every field's type is a built-in, `time.Time`, or a `view` row type or a slice of one, and every exported field has a JSON tag.
- [ ] **Step 2:** Run `go test ./lib/domain-orchestration/view -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Add `domain-task/subtasks` to the code's imports: `view` may import any domain below orchestration, and the folder rules (`view: ['-']`) are about orchestration's own folders only.
- [ ] **Step 4:** Run the full suite (golden unchanged: nothing renders Items yet), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `view: Item and Assemble`.

### Task 100: `view.Composer.Gather`

**Files:**
- Create: `lib/domain-orchestration/view/gather.go`, `gather_test.go`

**Interfaces:**
- Produces:
  ```go
  // Composer gathers Facts. It holds the caches (Decision 5); keep one for
  // as long as a UI reloads.
  type Composer struct { /* st, tasksDir; caches; and for tests: now func() time.Time,
                            lastCommit func(string) time.Time, probeFiles func(...) */ }
  func New(st *sqlite.Store, tasksDir string) *Composer
  // Gather reads every fact (Decision 3). Any database error fails it; tmux,
  // git and file failures read as today (Decision 4).
  func (c *Composer) Gather(ctx context.Context) (Facts, error)
  // readDB makes the database reads, in Gather's one read-only transaction.
  func readDB(q sqlite.Tx, f *Facts) error
  ```
- `readDB` calls:
  - `task.All`;
  - `members.All`, turned around;
  - `worktree.List`;
  - `session.AllIn`;
  - `ports.Numbers`;
  - `runs.LatestFor` and `runs.LatestSuccessFor` on every worktree id;
  - `status.Reporting`;
  - `conversation.Latest` on the panes' agent ids.

- [ ] **Step 1: Write the failing tests.** Each uses a temp store and, where it needs tmux, the sandbox's private socket through `t.Setenv("WISP_TMUX_SOCKET", …)`:
  - `TestGatherReadsEveryFact`: one task with a worktree in a temp git repo, a port block, a setup run, a running session with a reporting pane and a conversation. Every map in `Facts` has its entry.
  - `TestGatherReadsCommitsOnlyForTasksNotRunning`: with `lastCommit` stubbed to count calls, a running task's worktrees aren't asked; a stopped task's, archived included, are.
  - `TestCommitTimesAreCachedForFiveMinutes`: two gathers 4m59s apart on the stubbed clock call `lastCommit` once per path; at 5m01s, again.
  - `TestSetupReadsAreCachedForThreeSeconds`: the lock and hashes are read once within 3 s, again after; the runs come fresh each time. A run finished between two gathers shows at once.
  - `TestGatherWithNoTmuxServerShowsNothingRunning`: an empty `Running`, no error; `Assemble` then gives every item not `Live`.
  - `TestGatherFailsWhenTheDatabaseFails`: on a closed store it returns an error and zero `Facts`.
  - `TestGatherRunsGitAtMostEightAtOnce`: a stubbed `lastCommit` that records how many run at once, over 20 worktrees; the most is 8.
- [ ] **Step 2:** Run `go test ./lib/domain-orchestration/view -run Gather -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `ctx` goes to `BeginTx`; between the stages `Gather` returns `ctx.Err()` if it's set.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `view: Gather, with its caches`.

### Task 101: `wisp list` renders Items

**Files:**
- Modify: `command/list.go`, `command/list_test.go`, `.deplint.rules.yml` (`command` gains `domain-orchestration`), `DEPENDENCIES.md` (regenerated), `command/testdata/reads.golden` (Decision 9's hunks)

**Interfaces:**
- Produces:
  ```go
  // listRows is list's table and JSON rows from Items: tasks with
  // worktrees, archived ones only with all, sorted by name.
  func listRows(items []view.Item, all bool) []listTask
  ```
  `listTask` keeps its JSON tags. `Folder` is `Item.Folder`, else the first repo's path, as today. `old` is `Item.OldLayout`; `Title` is `Line` when `LineIsTitle`. `listTasks`, `visible` and `titlesByTask` go; `printTable` and `aboutCell` stay.

- [ ] **Step 1: Write the failing tests.** `list_test.go`'s tests build Items instead of worktrees:
  - `TestListMarksStateAndHidesArchived`, `TestListShowsOneRowPerTaskWithItsRepos`, `TestListShowsTheFirstAgentsTitleWhenThereIsNoOutcome`, `TestListJSONKeepsOnlyTheStoredOutcome`, rewritten on `listRows`;
  - `TestListSkipsTasksWithNoWorktree`;
  - `TestListFailsWhenTheDatabaseFails` (`isolatedState`, with the `port_block` table dropped after the store is first opened): `RunList(nil)` returns an `internal` error and prints nothing (Decision 14).
- [ ] **Step 2:** Run `go test ./command -run 'List' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `RunList`: open the store and config, `view.New(st, cfg.TasksDir).Gather(ctx)`, `view.Assemble(f, time.Now())`, then `listRows` and print.
- [ ] **Step 4:** Run `go test ./command -run TestReadsMatchTheGoldenFile -count=1`. Expected: FAIL, only in `list` and `list --all`'s rows for `M`, from `☾ dormant` to `no session`. Run with `-update-reads` and check `git diff` shows only those lines.
- [ ] **Step 5:** Run the full suite (`exits.golden` unchanged), deplint, `diagram` and lint. Expected: PASS. `grep -n 'pick\.' command/list.go` prints nothing.
- [ ] **Step 6:** Commit: `list: renders Items (Decision 9: dormant counts every worktree's commits)`.

### Task 102: `wisp info` renders an Item

**Files:**
- Modify: `command/info.go`, `command/info_test.go`, `command/info_subtasks_test.go`, `command/testdata/reads.golden` (Decisions 10–12's hunks)

**Interfaces:**
- Produces:
  ```go
  // printInfo writes info's rows for it; only, when not empty, names the
  // one worktree (its RepoRow.ID) to show.
  func printInfo(out io.Writer, it view.Item, only string)
  func setupLine(s view.SetupRow) string
  func numberLine(n, first, last int) string
  ```
  `RunInfo` still resolves its argument with `lookupTarget`, so `exits.golden`'s cases are unchanged. Then it gathers, assembles, and finds the Item whose `ID` is the target task's. The `state` row's old layout comes from:
  - the task (`Item.OldLayout`) when the target is a task;
  - the worktree (`RepoRow.OldLayout`) when it is one, as `refuseOldLayout` decides today.

  `parentAndSubTaskRows`, `worktreeInfo` and `allArchived` go.

- [ ] **Step 1: Write the failing tests:**
  - `info_test.go`:
    - `TestInfoSaysWhereSetupStands` and `TestNumberLineShowsThePortBlock`, on `setupLine(view.SetupRow)` and `numberLine`, with today's texts;
    - `TestInfoOfOneWorktreeShowsOnlyIt`.
  - `info_subtasks_test.go`:
    - the four row tests, on `printInfo` with built Items;
    - `TestParentAndSubTaskRowsReportAFailedRead` is replaced by `TestInfoFailsWhenTheDatabaseFails`: in `isolatedState`, with task `a` recorded and then the `port_block` table dropped, which `lookupTarget` doesn't read, `RunInfo([]string{"a"})` returns an `internal` error and prints nothing (Decision 14).
- [ ] **Step 2:** Run `go test ./command -run 'Info|SetupLine|NumberLine' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `TestReadsMatchTheGoldenFile`. Expected: FAIL in exactly these cases:
  - `info I`: no `state  worktree missing` row (Decision 10);
  - `info P`: the agent rows reordered, needs you first (Decision 11);
  - `info R`: no agent rows (Decision 12).

  Run with `-update-reads` and check `git diff` shows only those.
- [ ] **Step 5:** Run the full suite (`exits.golden` unchanged), deplint and lint. Expected: PASS. `grep -nE 'tmux\.|agent\.Get|SessionPanes|setupStateOf|pick\.' command/info.go` prints nothing.
- [ ] **Step 6:** Commit: `info: renders an Item (Decisions 10–12)`. The PR body lists Decisions 9–12 and 14 with a before and after for each, says there's no migration, and says rolling back is installing the previous build.

**5b is merged and installed before 5c starts.**

---

## 5c: the picker (PR `arch/5c-view-picker`)

### Task 103: The picker renders `view.Item`

**Files:**
- Modify:
  - `pick/model.go`, `pick/view.go`:
    - `Item`, `Agent`, `Repo` and `SetupState` go;
    - `Options.Load` returns `[]view.Item`, and `Options.SetupState` goes;
    - `Actions` take `*view.Item`;
    - `nest`'s family section is its member with the lowest `Urgency`;
    - `nextWaiting` orders by `Urgency`, then the oldest `Since`;
    - `needsSetup` reads `RepoRow.Setup.Rerun`;
    - `canStart` and `canRerunSetup` become functions of `*view.Item`;
    - `aboutOrFallback` reads `Line` and `LineIsTitle`.
  - `pick/data.go`: deleted. `Load`, `rollUp`, `lastCommit` and its cache, `sortAgents` and `Sort` go; `aboutOrFallback` moves to `view.go`.
  - `pick/data_test.go`: deleted. Its tests now live in `view`'s (`TestDormant`, `TestSessionNameFallsBackToTheTaskName`) and `worktree`'s (Task 95).
  - `pick/model_test.go`, `pick/view_test.go`, `pick/highlight_test.go`: build `view.Item`s.
  - `command/pick.go`:
    - `newPicker` builds one `view.Composer` and loads through `Gather` and `Assemble`;
    - `setupCache` and `pickActions.setupState` go;
    - `Rerun`, `Create`, `Unsaved`, `Start` and `Switch` read the Item's fields: `Name` for wisp commands, `Session` for tmux, `RepoRow.Path`, `.Address`, `.Gone` and `.Setup.Rerun`.
  - `command/testdata/reads.golden`: Decision 13's hunk.
- Test: the files above

**Interfaces:**
- Consumes: `view.Item`, `view.New`, `(*Composer).Gather`, `view.Assemble` (Tasks 99, 100).
- Produces:
  ```go
  // package pick
  type Options struct {
      Serve   bool
      Actions Actions
      Load    func() ([]view.Item, error)
      From    func() string
      Restart func() bool
      Now     func() time.Time
  }
  func (m *Model) SetItems(items []view.Item)
  // package command
  func newPicker(st *sqlite.Store, cfg *config.Config, serve bool, now func() time.Time) (*pick.Model, *pickActions)
  ```
  `newPicker` gains `cfg` for `view.New`'s tasks folder; Task 94's test passes the sandbox's.
  The picker keeps its own copy of each reload's slice and points into it, so the `*view.Item` it hands to `Actions` stays valid until the next reload.

- [ ] **Step 1: Write the failing tests.** Change `pick`'s tests to build `view.Item`s with `Attention`, `Urgency` and `Since` set, as `Assemble` would set them. Add:
  - `TestFamilySectionIsItsMostUrgentMember`: a running parent `idle` with a `needs_you` sub task sits under NEEDS YOU, from `Urgency` alone.
  - `TestNextWaitingTakesTheLongestWaiting`: two needs you and one done; the older needs you first, then the other, then the done.
  - `TestRerunSetupIsOfferedOnlyWhenARepoWantsIt`: a running item whose only repo has `Setup.Rerun` false and `Stale` true doesn't show `s rerun setup` (Decision 13).
  - In `command/pick_test.go`, `TestRerunAsksForTheReposThatWantIt`: `setupNames` on an Item with one repo `Rerun` gives that repo's address; with none, every repo's.
- [ ] **Step 2:** Run `go test ./pick ./command -run 'Pick|Picker|Family|NextWaiting|Rerun|View|Model' -count=1`. Expected: FAIL (compile).
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `TestReadsMatchTheGoldenFile`. Expected: FAIL only in the `picker: S selected` frame's key line, which loses `s rerun setup` (Decision 13). Run with `-update-reads` and check `git diff` shows only that line.
- [ ] **Step 5:** Run the full suite (`exits.golden` unchanged), deplint and lint. Expected: PASS. Then:
  - `grep -rn 'task\.\|domainagent\|gateway/' pick/*.go` prints nothing;
  - `grep -n 'func rank\|LastCommit\|commitCache' pick/*.go` prints nothing.
- [ ] **Step 6:** Commit: `pick: renders view.Item (Decision 13)`.

### Task 104: `agent.List` goes; comments, deplint and docs; rehearsal

**Files:**
- Modify:
  - `lib/domain-agent/agent/records.go`, `queries.sql`: `List`, `Listed` and `ListedPanes` go; `TestEveryLatestAgentSubqueryIsTheSame`'s list loses `ListedPanes`;
  - every comment `grep -rn 'stage 5' lib pick command` finds (33 on `c3adde7`):
    - where the read is gone, the comment goes;
    - where it stays under Decision 15, it says "until stage 7" and why: "hooks read one pane at a time", "the status line isn't an Item" or "restore reads its own records";
    - where it joins two folders of one domain, it says that, and no stage;
  - `lib/domain-status/status/queries.sql`: the note "also written in domain-agent's ListedPanes" goes;
  - `.deplint.rules.yml`: `pick: [domain-orchestration, domain-status]`;
  - `DEPENDENCIES.md`, domain READMEs (regenerated);
  - `lib/domain-orchestration/README.md`: a `view` section;
  - `lib/domain-orchestration/view/doc.go`;
  - `lib/domain-agent/README.md`, `lib/domain-status/README.md`, `lib/domain-task/README.md`, `lib/domain-setup/README.md`, `lib/domain-session/README.md`, `lib/domain-worktree/README.md`: what each now offers the composer;
  - `README.md`'s developer section: "Reading: the composer".
- Test: `lib/domain-agent/agent/latest_test.go`

**Interfaces:**
- The `view` section of `lib/domain-orchestration/README.md` says:
  - what `Gather` reads and in what order (Decision 3);
  - what fails it and what doesn't (Decision 4);
  - the caches and their windows (Decision 5);
  - that `Assemble` is the only caller of `task.Dormant`, `task.Archived`, `status.Before`, `status.MostUrgent`, `runs.StateFrom`, `runs.StaleFrom`, `runs.WantsRerun` and `ports.Block` for display;
  - "Adding a fact": a read in `readDB` or a tmux, git or file read in `Gather`, a field in `Facts`, and the `Item` field set in `assembleTask`, each with an `Assemble` table test. Stage 6 adds `Runs` this way (Decision 8).

- [ ] **Step 1:** Delete `agent.List`. The compiler confirms nothing calls it. Regenerate sqlc.
- [ ] **Step 2:** Update the comments and docs. Then:
  - `grep -rn 'stage 5' lib pick command README.md` prints nothing;
  - `grep -rn 'setup_pane' lib --include='*.sql'` finds only `domain-status/status/queries.sql`.
- [ ] **Step 3:** Run `go run ./tools/deplint diagram`, then the full suite, deplint, lint and `sqlc diff`. Expected: PASS. `DEPENDENCIES.md` loses `pick`'s edges to `domain-agent`, `domain-task`, `domain-worktree` and the gateways.
- [ ] **Step 4: Rehearsal.**
  1. Take two `.backup` copies of your database.
  2. Build `origin/main` (before 5a) and this branch.
  3. In a sandbox, on each copy, with `TZ=UTC`, run:
     - `wisp list --all`;
     - `wisp list --all --json`;
     - `wisp info <task>` for every task.

     Use the old build on copy A and the new on copy B. Expected: the `diff` shows only lines Decisions 9–12 explain, each named in the report.
  4. Time `wisp list --all` and `wisp info <a stopped task>` five times on each build, and `Gather` alone on copy B (a test binary flag, or a one-off `main` in the scratchpad that imports `view`). Put the medians in the report.
  5. Open the picker in the sandbox against copy B for 30 seconds and check that it reloads and that no lockfile is hashed more often than every 3 s (count with a temporary log line in the scratchpad build, not committed).
- [ ] **Step 5:** Commit: `view: the composer serves every UI; agent.List goes`. The PR body says:
  - stage 5 is complete;
  - which behaviour changed (Decisions 9–14, in 5b and here);
  - the rehearsal's diff and timings;
  - there's no migration, so rolling back is installing the previous build.

**5c merged and installed completes stage 5.** Stage 6 adds workflow runs to `Facts` and `Item` the way Decision 8 sets out. Stage 7 moves `Item` into `wire` and serves `Gather` from the daemon.

---

## Questions only the owner can answer

1. **Decision 9: dormant counts commits on every worktree of a task,** archived ones included, as the picker does. `wisp list` stops calling such a task dormant.
   - **Recommended: accept.** A commit is activity wherever it is, and the two UIs disagree today. Only a task with some but not all worktrees archived is affected.
2. **Decision 10: a worktree is gone when its folder has no `.git`.** `wisp info` stops trusting the `missing` flag `wisp import` recorded.
   - **Recommended: accept.** `list`, the picker and `resume` already go by the folder, and the flag is only import's note of what it found.
3. **Decision 11: `wisp info` lists agents most urgent first,** as the picker does, instead of in the order their panes were registered.
   - **Recommended: accept.** One order everywhere, and the one that needs you comes first.
4. **Decision 12: `wisp info` lists agents only while the task's session is running.**
   - **Recommended: accept.** A pane row left with a status after tmux died isn't an agent you can reach, and the picker already hides it.
5. **Decision 13: the picker offers `s rerun setup` only when a worktree's setup failed, died or went stale and isn't running.**
   - **Recommended: accept.** It's the rule `s` already acts on, so the hint stops offering a key that does nothing new.
6. **Decision 14: when the database fails part-way, `wisp list` and `wisp info` fail with the error** instead of printing what they could read.
   - **Recommended: accept.** It's the design's "no partial gather". A half-read row can say something false (no parent, no outcome) with no sign of it.
7. **Decision 15: the joins across owners that hooks, the status line, `explain`, `jump`, restore and notify use stay until stage 7.**
   - The alternative is splitting each into owner reads now. That touches the hook path and the status line, which aren't Items.
   - **Recommended: stage 7.** There the daemon's handlers replace each caller, and the status line can render Items it already holds.
8. **Should `wisp list` show more of the Item:** the done mark, sub tasks, or `--json` printing whole Items?
   - **Recommended: not in this stage.** It keeps today's output, and each is one line in `listRows` later. `GET /v1/tasks` in stage 7 returns whole Items.
