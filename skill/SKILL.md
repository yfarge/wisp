---
name: wisp
description: Use when your working folder is under ~/.wisp/tasks, or when you need to add a repo to your task, start a separate task, set the task's outcome line, or understand wisp's setup, ports and database.
managed-by: wisp
---

# wisp

You run inside a wisp **task**: a folder under `~/.wisp/tasks/<task>` holding one **worktree** per **repo**, each on a branch named after the task. You are at the task folder. Run git inside a worktree folder (`<task>/backend`), never at the task folder. Address a task as `<task>` and one of its worktrees as `<task>/<repo>`; inside your task a bare `<repo>` works.

If a tool call is blocked or asks, the reason names the repo whose `.claude/settings.json` rule applied. wisp enforces each repo's rules for work in that repo.

## Set the outcome line

Once you understand the goal (usually after reading the ticket), run:

```
wisp about "<outcome>"
```

One line: what done looks like, in your words, not the ticket's title. Run it again when the goal changes. The user sees it in the picker. You may set only your own task's.

## Add a repo

1. `wisp add --repos <repo>` adds that repo's worktree to your task. It prints the worktree's folder and its setup window.
2. `wisp setup --wait <repo>` blocks until setup succeeds. Rely on the worktree after that.
3. Say in your reply what you added and why.

Added by mistake: `wisp remove <task>/<repo>`. It works only for a worktree you added and one that has no unsaved work; wisp refuses removing the task's last worktree.

## Start a separate task

For work you discover that belongs apart from this task:

1. Name it after the Linear ticket if there is one, else a short slug. The name must not be an existing task's or a repo's.
2. Write a brief to a file: what you found, where, what done looks like. Its first line becomes the outcome line.
3. `wisp add <name> --repos <repo> --brief <file>`. The new task's agent starts on the brief, saved as `BRIEF.md` in its folder.
4. Say in your reply that you started it.

## Your resources

- `wisp info` shows your task: worktrees, windows, agents, setup.
- Each repo's database is per task (backend's is `appdb_<task>`).
- Your ports come from the `WISP_NUMBER` environment variable (set once setup has run).
- Setup output is in the tmux window `<repo>:setup`. When setup fails, read that window, fix the cause, then run `wisp setup <repo>`.

## Your status

The user sees it in the picker. Finishing your turn marks you done; asking a question marks you as needing them.

## Ask the user

wisp refuses these for agents; ask the user instead: archive, rename or resume a task; remove a whole task, its last worktree, or use `--force`; open the picker; set another task's outcome line.

Never, though wisp won't stop you: switch the user's terminal; kill sessions or windows you didn't open; touch another task's folder.
