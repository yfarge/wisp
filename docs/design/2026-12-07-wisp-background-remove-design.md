# wisp remove returns at once; files are deleted in the background

2026-12-07 · short design · wisp (`~/worktrees/ws/ws`)

## Why

`wisp remove` holds the terminal for about a minute, and closing that terminal kills it partway. Nearly all of that minute is deleting files: a backend worktree has about 440,000 of them, mostly `node_modules`, and deleting a copy took 52 seconds. Stopping the session and dropping the database take a second or two. The picker and `wisp prune` run the same code, so they wait too.

## Goals

- `wisp remove` returns in a few seconds, from any terminal, the picker or `wisp prune`.
- Closing the terminal afterwards loses nothing: the deletion finishes anyway.
- An interrupted deletion (a crash or the laptop sleeping) finishes on its own later.

## Non-goals

- Making `wisp add` faster. Its 10 seconds is git writing out 75,000 files, which every tool we looked at waits for too. Revisit after this ships.
- A wisp server. No tool we looked at needs one for this.
- Showing pending deletions in `wisp list` or the picker.

## Anti-goals

- Deleting anything outside the trash folder, for example by following a symlink.
- Losing work: the checks for uncommitted changes and unpushed commits stay as they are, before anything moves.

## Approaches

1. **A wisp server** that the commands talk to, as Docker works. Rejected: another process to keep running and restart after upgrades, for a problem that's only file deletion.
2. **Move the folder aside and delete it in a detached process.** Chosen. This is how Worktrunk (`wt remove`, background by default) and workmux (`.workmux_trash_*`) do it. Renaming a folder on the same disk is instant, so the wait disappears instead of moving somewhere else.
3. **Like 2, but the deletion runs in a hidden tmux window.** Rejected: more moving parts than a detached process, for a job that needs no watching.

## Design

`cleanup` keeps its order: the checks, the `before-*` hooks, stopping the session and the port block's listeners. What changes is the worktree step:

1. Read the worktree's git admin folder (`.git/worktrees/<id>`) from its `.git` file.
2. Rename the worktree folder, or a task's whole folder once its last workspace goes, into `<worktree_dir>/.trash/<repo>-<name>-<timestamp>`. It's on the same disk, so the rename is instant.
3. Delete that one admin folder, so git forgets the worktree and the branch is free to delete. This is narrower than `git worktree prune`, which would also drop other worktrees whose folders happen to be missing, such as one on an unplugged drive.
4. Then the branch (`--delete-branch`), the records and the `after-*` hooks, as now.
5. Start `wisp _purge` detached (`setsid`), at background priority (`taskpolicy -b` on macOS). It takes a lock on the trash folder, deletes every entry in it, oldest first, and logs to `~/.local/state/wisp/logs/purge.log`. If a purge is already running, the new one exits.

`wisp add` and `wisp tmux-init` also start `_purge` when `.trash` isn't empty. That's how a deletion that was interrupted gets finished.

`remove` prints that the files are being deleted in the background, and where the log is.

## Left to the builder

- **A worktree outside `worktree_dir`** (an adopted one) can't be renamed into the trash on the same disk. It keeps today's behaviour: `git worktree remove --force`, in the foreground.
- **If the rename fails**, fall back to today's foreground removal.
- **Leftover processes** that are still running in the folder can keep writing into it while it's deleted. `_purge` tolerates "directory not empty" by retrying the entry on its next pass.
- **`after-workspace-remove` hooks** run before the files are gone. No current hook depends on them being gone.
- **Delete in parallel or with `os.RemoveAll`?** `os.RemoveAll` is fine for a background job. Worktrunk's parallel delete is about twice as fast, so it's an option later.
