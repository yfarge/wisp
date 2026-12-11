# wisp background remove: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `wisp remove` returns in a few seconds. The worktree is renamed into a trash folder, and a detached, low-priority process deletes it.

**Architecture:** `worktree` gains `Trash`, which renames the folder and makes git forget it, and `Purge`, which empties the trash under a lock. `command` gains the `_purge` entry point and `startPurge`, which spawns it detached. `cleanup` in `command/remove.go` uses `Trash` in place of `git worktree remove`. `wisp add` and `wisp tmux-init` call `startPurge` so interrupted deletions finish.

**Tech Stack:** Go, git, `syscall.Flock`, macOS `taskpolicy`.

**Spec:** `docs/design/2026-12-07-wisp-background-remove-design.md`

**Repo:** `~/worktrees/ws/ws`, branch `ws`. Commit locally, never push. Commit messages end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Global Constraints

- The trash folder is `<worktree_dir>/.trash`. Entries are named `<repo>-<name>-<YYYYMMDD-HHMMSS>`.
- The purge log is `~/.local/state/wisp/logs/purge.log` (under `$XDG_STATE_HOME` when set), appended to.
- The purge runs as `taskpolicy -b <wisp> _purge` when `taskpolicy` is on the PATH, else `<wisp> _purge`, with `Setsid`.
- Never delete outside the trash folder. Never follow a symlink.
- Only folders strictly inside `worktree_dir` (`insideDir`) are trashed. Anything else keeps today's `git worktree remove --force` in the foreground.
- Sandbox tests use `WISP_TMUX_SOCKET`, a fake `HOME`, `XDG_STATE_HOME` in a temp folder, and `WISP_NOTIFIER=off`.

## Review Focus

1. **Trashed worktrees adopted as workspaces.** `workspace.Adopt` walks `<worktree_dir>/<repo>/<name>` and takes anything with a `.git` entry, so `.trash/<entry>` would become a workspace of the repo `.trash`. Adopt must skip folders starting with `.`. *Test in Task 1.*
2. **Read-only folders.** pnpm and some installers leave `dr-xr-xr-x` folders, which `os.RemoveAll` can't empty. Purge must make them writable and delete them. *Test in Task 2.*
3. **Symlinks out of the tree.** pnpm's `node_modules` is full of links. Purge must delete the link, never its target. *Test in Task 2.*
4. **The same name trashed twice in one second** (remove, add, remove). The second entry must get a unique name, not fail or merge into the first. *Test in Task 1.*
5. **The branch must be deletable after `Trash`.** If git still thinks the branch is checked out, `--delete-branch` fails. *Test in Task 1.*

---

### Task 1: Trash a worktree, and keep adoption out of the trash

**Files:**
- Create: `worktree/trash.go`
- Create: `worktree/trash_test.go`
- Modify: `workspace/import.go` (`Adopt`'s loop over `repos`)
- Test: `workspace/import_test.go` (or the existing file with Adopt's tests)

**Interfaces:**
- Produces: `func Trash(path, trashDir, label string, now time.Time) (string, error)` in `worktree`. It returns the entry's new path. On error, nothing has moved.

- [ ] **Step 1: Write the failing tests** in `worktree/trash_test.go`. Reuse `gitIn` from `remote_test.go`, which is in the same package.
  - `TestTrashMovesTheWorktreeAndGitForgetsIt`: make a repo with a worktree on branch `feat` at `<dir>/wt`, then `Trash(wt, <dir>/.trash, "backend-feat", now)`. Expect:
    - `wt` is gone;
    - the returned path is `<dir>/.trash/backend-feat-<now as 20061207-150405>` and holds the files;
    - `git worktree list --porcelain` no longer names `wt`;
    - `git branch -D feat` succeeds.
  - `TestTrashGivesTheSameNameInOneSecondItsOwnEntry`: trash two folders with the same label and `now`. Both survive, at different paths.
  - `TestTrashMovesAPlainFolder`: a folder with no `.git` moves, and no error.
  - `TestTrashLeavesAnAdminFolderThatPointsElsewhere`: hand-write `wt/.git` as `gitdir: <admin>`, where `<admin>/gitdir` names some other path. After `Trash`, `<admin>` still exists.
- [ ] **Step 2: Write the failing test** `TestAdoptSkipsDotFolders` next to Adopt's existing tests. A worktree at `<root>/.trash/backend-x-1` isn't adopted, and one at `<root>/backend/x` still is.
- [ ] **Step 3: Run them and see them fail.**
  Run `go test ./worktree/ ./workspace/`. Expected: `undefined: Trash`, and the adopt test fails because `.trash` is adopted.
- [ ] **Step 4: Implement `Trash`.**
  - Read the admin folder from `path/.git` (`gitdir: <abs>`) before moving anything.
  - `os.MkdirAll(trashDir)`, then `os.Rename` to the first free name of `label-<timestamp>`, then `label-<timestamp>-2` and so on.
  - Then remove the admin folder, but only if its `gitdir` file names `path/.git`, so a worktree whose git admin is shared or unexpected is left alone.
- [ ] **Step 5: Make `Adopt` skip any repo folder whose name starts with `.`.**
- [ ] **Step 6: Run `go test ./worktree/ ./workspace/`.** Expected: PASS.
- [ ] **Step 7: Commit:** `feat: worktree.Trash moves a worktree aside and git forgets it`.

### Task 2: Purge the trash

**Files:**
- Modify: `worktree/trash.go`
- Test: `worktree/trash_test.go`

**Interfaces:**
- Produces: `func Purge(trashDir string, log io.Writer) (busy bool, err error)`. It takes an exclusive, non-blocking `flock` on `trashDir/.lock`. If another process holds the lock, it returns `busy == true` and deletes nothing. Otherwise it deletes every entry except `.lock`, oldest modification time first, writing one line per entry to `log` (its path, then `deleted` or the error). It repeats passes until a pass finds no entries or deletes none. `err` is the first deletion error, after every entry has been tried.

- [ ] **Step 1: Write the failing tests.**
  - `TestPurgeEmptiesTheTrash`: two entries holding nested files. Afterwards only `.lock` is left, and the log names both entries.
  - `TestPurgeDeletesReadOnlyFolders`: an entry holding `a/b/file`, with `a/b` at mode `0555`. It's deleted.
  - `TestPurgeNeverFollowsSymlinks`: an entry holding a link to `<dir>/outside`, which holds `keep.txt`. The entry is deleted and `outside/keep.txt` survives.
  - `TestPurgeIsBusyWhileAnotherHoldsTheLock`: flock `.lock` yourself, then `Purge` returns `busy == true` and the entry is still there.
- [ ] **Step 2: Run them and see them fail.** Run `go test ./worktree/ -run Purge`. Expected: `undefined: Purge`.
- [ ] **Step 3: Implement `Purge`.**
  - Delete each entry by walking it without following links (`os.Lstat`). `chmod u+rwx` each folder before reading it, then remove its contents, then the folder.
  - Use `os.RemoveAll` only for a symlink or a file at the top level.
- [ ] **Step 4: Run `go test ./worktree/`.** Expected: PASS.
- [ ] **Step 5: Commit:** `feat: worktree.Purge empties the trash under a lock`.

### Task 3: remove trashes the worktree, and purges in the background

**Files:**
- Create: `command/purge.go`
- Create: `command/purge_test.go`
- Modify: `command/remove.go` (`cleanup`, the worktree step at `if isWorktree { worktree.Remove … }` and the leftover-folder block after it)
- Modify: `command/add.go` (after config load), `command/status.go` (`RunTmuxInit`)
- Modify: `main.go` (`case "_purge"`), `README.md` (the `wisp remove` paragraph)

**Interfaces:**
- Consumes: `worktree.Trash` and `worktree.Purge` from Tasks 1 and 2.
- Produces:
  - `func trashDir(cfg *config.Config) string`, which is `filepath.Join(cfg.WorktreeDir, ".trash")`;
  - `func purgeLog() string`;
  - `func purgeCommand(exe string, lookPath func(string) (string, error)) []string`;
  - `func startPurge(cfg *config.Config)`, a no-op when the trash has no entries besides `.lock`;
  - `func RunPurge(args []string)`, which is `_purge`.

- [ ] **Step 1: Write the failing tests** in `command/purge_test.go`.
  - `TestPurgeRunsAtBackgroundPriorityWhereItCan`:
    - with a `lookPath` that finds `taskpolicy` at `/usr/sbin/taskpolicy`, `purgeCommand("/u/bin/wisp", …)` is `["/usr/sbin/taskpolicy", "-b", "/u/bin/wisp", "_purge"]`;
    - with one that finds nothing, it's `["/u/bin/wisp", "_purge"]`.
  - `TestPurgeLogLivesInTheStateFolder`: with `XDG_STATE_HOME=/s`, `purgeLog()` is `/s/wisp/logs/purge.log`.
- [ ] **Step 2: Run `go test ./command/ -run Purge` and see it fail** (`undefined`).
- [ ] **Step 3: Implement `command/purge.go`.**
  - `startPurge` spawns `purgeCommand(exe(), exec.LookPath)` with `Setsid`, and stdin, stdout and stderr on `/dev/null`.
  - `RunPurge` appends to `purgeLog()` (creating `logs/`) and calls `worktree.Purge(trashDir(cfg), f)`. It exits 0 when busy.
- [ ] **Step 4: Change `cleanup`.**
  - When the worktree folder exists and `insideDir(ws.WorktreePath, cfg.WorktreeDir)`, call `worktree.Trash(ws.WorktreePath, trashDir(cfg), ws.RepoName+"-"+ws.Name, time.Now())`.
  - On error, print `wisp: warning: couldn't move <path> to the trash (<err>); removing it here` and fall through to today's `worktree.Remove` plus the leftover `RemoveAll`.
  - Outside `worktree_dir`, keep today's code exactly.
  - After the records are deleted, call `startPurge(cfg)` if anything was trashed, and print `wisp: deleting its files in the background (log: <purgeLog()>)`.
  - The task folder's `RemoveAll` stays: once its worktrees are in the trash, it holds only the `.claude` link.
- [ ] **Step 5: Wire it up.**
  - `main.go`: `case "_purge": command.RunPurge(filtered[1:])`.
  - Call `startPurge(cfg)` in `RunAdd`, after config load, and in `RunTmuxInit`.
  - README: after "`--delete-branch` deletes it if it's merged…", add: "The worktree is moved into `<worktree_dir>/.trash` and deleted in the background, so `wisp remove` returns in a few seconds; `~/.local/state/wisp/logs/purge.log` logs it, and the next `wisp add` or tmux start finishes a deletion that was interrupted."
- [ ] **Step 6: Run everything.**
  Run `gofmt -l .` (expect no output), `go vet ./...`, `go test ./... -count=1`, and `WISP_TEST_BASH=/bin/bash go test ./scripts/setup/ -count=1`. Expected: PASS.
- [ ] **Step 7: Check it for real.**
  - `go build -o ~/.local/bin/wisp .`
  - Create `wisp-purge-check` in backend with `--no-attach`. Wait for its setup run to finish (`setup_runs.finished_at`).
  - Run `time wisp remove backend/wisp-purge-check --delete-branch`. Expected: it returns in under 5 seconds, and the branch is deleted.
  - Then `~/worktrees/.trash` empties within about a minute, `purge.log` names the entry, `wisp list` doesn't show `.trash`, and no `appdb_wisp_purge_check` database is left.
- [ ] **Step 8: Commit:** `feat: wisp remove returns at once; files are deleted in the background`.
