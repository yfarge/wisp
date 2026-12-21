---
name: wisp
description: Use at the start of every session whose working folder is under ~/.wisp/tasks, and again whenever the work's goal or state changes there, to set the task's outcome line (`wisp about`) and keep your conversation's name current (`wisp title`). Also use to add a repo to your task, start a separate task, find your ports or database, read or fix a failed setup, or understand what wisp lets an agent do.
managed-by: wisp
---

# wisp

You run inside a wisp **task**: a folder under `~/.wisp/tasks/<task>` holding one **worktree** per **repo**, each on a branch named after the task, with one tmux session. Your working folder is the task folder. Run git inside a worktree folder (`<task>/backend`), never at the task folder. Address a task as `<task>` and one of its worktrees as `<task>/<repo>`; inside your task a bare `<repo>` works.

If a tool call is blocked or asks, the reason names the repo whose `.claude/settings.json` rule applied: wisp enforces each repo's rules for work in that repo.

## The outcome line

The outcome line is how the user follows your work without opening your window. It shows under the task's name in the picker (`prefix + s`), and in `wisp list` and `wisp info`. A missing line leaves the user guessing; a stale one misleads them. Keeping it true is part of the job, as much as the code.

### Its shape

```
<goal> · <state>
```

- **Goal first, 35 characters at most**: what done looks like, in plain words, starting with a verb. The picker widens to fit the whole line on a wide screen, but a narrow one shows only about 35 characters, so count them: a longer goal loses its end there. Shorten by dropping detail, not meaning: `Move stored session tokens off the legacy auth service` (54) becomes `Move tokens off legacy auth service` (35); `Add pagination to the audit log page in the admin dashboard` (59) becomes `Paginate the audit log for admins` (33).
- **State after a ` · `**: where the work stands now, in two to five words: `exploring`, `plan agreed`, `fixing tests`, `PR #412 in review`, `blocked on design`, `merged`.
- One line, under about 80 characters in all. No ticket ID (the task's name already shows it) and not the ticket's title copied: say what done means in your words.

| Good | Why not the other |
| --- | --- |
| `Retry webhook deliveries on timeout · PR #412 in review` (goal: 35) | `fix-webhooks: Webhook deliveries fail silently after a gateway timeout`: the ticket's title, with the name wasted at the start |
| `Lock audit log rows at export time · fixing tests` (goal: 34) | `Working on the audit log row lock`: no goal, no state |
| `Sort ~/work/docs into ERDs and RFCs · moving files` (goal: 35) | `The legacyWebhookQueue cleanup stack (#412..#437) is green and its manual-replay delivery write is fixed`: too long for the picker on any screen, and no state |

### When to set it

- **In your first turn.** Run `wisp info` and read its `about` row. If there's none, set the line as soon as you know the goal, before the long part of the work, not at the end. If there's one and it describes your work, keep it, and fix the state if it's wrong.
- **When you were moved or resumed into a task** whose line describes other work, ask the user in one line whether to replace it, and with what. Someone else's line may still matter to them. Keep working on what they asked meanwhile: the question is about the line, not a reason to stop.
- **Whenever the goal or the state changes**, in the same turn and before your reply: the user redirects you, the scope grows or shrinks, you open or merge a PR, you get blocked or unblocked, you finish. If the line would read differently now, update it.
- **Once per change, not at every step.** The user reads the line between turns, so the steps inside one turn (`checking`, `reading the code`) don't need their own update. In a turn, set it when you first know the goal, then at most once more just before you reply, if the state it should show has changed by then.

```
wisp about "<goal> · <state>"
```

You may set only your own task's line and your sub tasks'; `wisp about --clear` removes it.

## When your work is done

When your task's work is merged or abandoned, tell the user and mark the task:

```
wisp done "<reason>"
```

The reason is one line, such as `merged in #31` or `abandoned: the ticket was closed`. It only marks the task; the user removes it (`x` in the picker, or `wisp remove`). You can't remove your own task. If you marked it too soon or work continues, `wisp done --clear` withdraws the mark. You may mark your own task and your sub tasks, `wisp done <sub task> "<reason>"`.

## Your conversation's name

The picker and every notification name your conversation, which tells the task's agents apart. Claude Code names it once, from the first prompt, so it goes stale when the work moves on. Name it yourself:

```
wisp title "<name>"
```

- **What it says**: what this conversation is doing, in at most 30 characters, such as `Notification layout` or `Review the add race`. Not the task's goal: the outcome line says that.
- **When**: in your first turn, once you know what the conversation is for, and whenever that changes, such as the user moving you to new work or the task's goal changing. Not every turn.
- **wisp reminds you** with the user's first message, and again after the task's goal changes, with the name it has now. Rename if it doesn't fit; leave it if it does.
- **It shows from the user's next message**, since Claude Code lets wisp name it only as a prompt arrives.
- **Your name replaces any earlier one**, Claude Code's or a `/rename`'s: keeping it current is your job. The user can run `wisp title` too, for the conversation in their own pane.

## When wisp doesn't answer

If a `wisp` command says "wispd isn't answering" or "isn't installed", tell the user, and run `wisp doctor`. It only reads, so you may run it. Don't try to install or restart wispd: that is the user's.

While wispd is down, each Bash command and each file tool call (reading, writing, editing or searching files) in a task waits for the user's approval ("wisp couldn't reach wispd; asking you"), since wisp can't check the repos' rules for them. Other tools don't ask. That is expected: say so if the user asks why.

## Add a repo, or start a separate task?

**Add a repo** when this task's outcome can't ship without a change there: the frontend that calls the endpoint you're changing, the shared package your fix needs.

1. `wisp add --repos <repo>` adds its worktree to your task and prints its folder and its setup window.
2. `wisp setup --wait <repo>` blocks until setup succeeds. It fails, naming the log, when setup fails, or when setup ended without finishing and hasn't restarted within 10 s. Rely on the worktree only after it succeeds.
3. Update the outcome line if the goal grew, and say in your reply what you added and why.

Added by mistake: `wisp remove <task>/<repo>`. In your own task it works only for a worktree your task's agents added, and never for its last worktree; either way, only when the worktree has no unsaved work.

**Start a separate task** when the work has its own definition of done and could merge on its own: a bug you found on the way, a refactor the fix doesn't need, a follow-up ticket. Putting it in this task would tangle its branches and its outcome line.

1. Name it after the Linear ticket if there is one, else a short slug. It can't be an existing task's name or a repo's.
2. Write a brief to a file: what you found, where, what done looks like. Its first line becomes the new task's outcome line, so write it in the shape above.
3. `wisp add <name> --repos <repo> --brief <file>`. The new task's agent starts on the brief, saved as `BRIEF.md` in its folder.
4. Say in your reply that you started it, and why it's separate. wisp records it as a sub task of your task: your `wisp info` lists it, and it stays when your task is removed.

If you can't tell which it is, ask the user.

## Your resources

- **`wisp info`** shows your task: its outcome line, number and port range, each worktree's path, branch and setup state with its log's path, and the agents running.
- **Ports and databases**: per-repo setup scripts write each worktree's ports and database names to its untracked `mise.local.toml`. Read them there; never guess them or use the main checkout's.
- **Setup**: its output is in the tmux window `<repo>:setup` and in the log `wisp info` names. When setup fails, `wisp setup --wait <repo>` fails too and names the log. Read it, fix the cause, then run `wisp setup <repo>`, which reruns the failed setup in its window, and `wisp setup --wait <repo>` again.

## Your status

The user sees it in the picker and gets notifications from it. Finishing your turn marks you done; asking a question marks you as needing them. Either way, check the outcome line's state is still true before you finish.

## Ask the user

You act on your own task and its sub tasks, and on nothing else. Your sub tasks are the tasks your task's agents started, and theirs, all the way down. Every wisp command that changes a task follows these rules; wisp refuses the rest, so ask the user instead.

- **Your task and its sub tasks:** add a repo, rerun setup, set the outcome line, mark the task ready to remove.
- **Remove a worktree:** in your own task, only one your task's agents added; in a sub task, any.
- **Archive, rename, resume or remove a whole task:** only a sub task, never your own task.
- **Never:** anything in a task outside your task and its sub tasks; lose work with `--force` or `--allow-unpushed`.
- **The user's alone:** the picker, `wisp jump`, `wisp migrate`, `wisp db restore`, `wisp import`, `wisp install-hooks` and `wisp daemon install` or `uninstall`.

Reads such as `wisp list` and `wisp info` work for any task. The commands your hooks run (`wisp pane`, `wisp hook`), which set your pane's status and resume command, aren't checked against these rules yet: leave them to your hooks.

Never, though wisp won't stop you: switch the user's terminal; kill sessions or windows you didn't open; touch another task's folder.
