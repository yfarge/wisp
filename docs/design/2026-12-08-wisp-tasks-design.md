# wisp: everything is a task, and agents can work with tasks

2026-12-08 · design · wisp (`~/worktrees/ws/ws`)

## Why

An agent working on something often discovers it needs another repo: a backend change needs a frontend change, or a model in the tools repo. Today it can't get one. It runs in a lone workspace (`backend/cache-tab`) or a task folder that isn't a repo, `wisp add` can't find the other repo from there, a lone workspace can't become a task, and `wisp add` would switch the user's terminal. So the user stops and does it by hand.

A second pain: an agent working across several worktrees is blocked by the hooks of the folder it started in. Backend's TypeScript rules judge frontend files; the tools repo's SQL and worktree checks block backend commands. The rules are right for their repo and wrong everywhere else.

A third: a task's name is usually a ticket number. It scopes the task to an outcome, but the picker doesn't say what that outcome is, so the user has to open the task to find out.

The user also wants to measure utilization and friction in this workflow, to optimize for the pain points. Today wisp keeps little history, and removing a workspace deletes what it kept.

## Goals

- **One concept: the task.** A task has a name, a folder, one tmux session, one port number, and one or more repo worktrees. A lone workspace is a task with one repo.
- **Agents can, without asking:** add a repo to their task, remove a repo they added by mistake, and start a new task (with a brief) for work they discover.
- **Each repo's hooks and permissions apply only to work in that repo**, whatever folder the agent started in.
- **A durable record** of who did what (the user or an agent, and which task's agent), task lifecycle, setup results and hook blocks, so utilization and friction can be measured later.
- **Each task shows its outcome** in one line, in the picker's list, `wisp list` and `wisp info`, written by its agent.
- **A skill** that teaches agents how to work with wisp.
- **One command moves today's workspaces** into the new layout.

## Non-goals

- The metrics themselves (what to compute, how to report). That's the next design, built on the record this one adds.
- Changing setup scripts, databases or port allocation. A repo in a task keeps its own setup, database (`appdb_<task>` for backend) and the task's port block, as tasks do today.
- Remote control or phone access (out of scope for wisp).

## Anti-goals

- An agent switching the user's terminal, or archiving, removing, renaming or resuming tasks.
- A repo's rules being silently lost for work in that repo. (Rules not tied to work in a repo are dropped on purpose; see "Task settings".)
- Losing work in the migration: uncommitted changes, conversations, or running agents mid-turn.

## Decisions made with the user

1. Everything is a task; `wisp add` creates one or adds repos to one.
2. The agent always starts in the task folder, even with one repo, so it never has to move when repos are added.
3. Tasks live in `~/.wisp/tasks/<task>/<repo>`.
4. A one-off `wisp migrate` moves today's workspaces now.
5. wisp builds each task's Claude settings from its repos; each repo's hooks and permissions apply only to work in that repo. A task-level section holds settings for every task.
6. Repo hooks not tied to work in a repo (session start, every prompt, stop) don't carry into tasks. Today that drops a repo's web-only session script (a no-op locally: it only runs on Claude Code on the web) and another repo's prompt check. Either can go in the task-level section.
7. Agents may add repos, remove a repo they added by mistake, and start new tasks, without asking; they say in their reply what they did and why.
8. Record who started each task and the other events, durably, for metrics.
9. Each task has a one-line outcome, written by its agent (not fetched from Linear).
10. The vocabulary is **task** and **worktree**; "workspace" goes, in the code too (see "Vocabulary").

## Approaches

**Framing.**
1. *Keep lone workspaces and tasks, and let a lone workspace become a task.* Rejected: moving a worktree out from under a running agent forces a restart, and wisp keeps two layouts.
2. *Everything is a task.* Chosen: one layout, and adding a repo is the same for every task.

**Where the agent starts in a one-repo task.**
1. *In the repo, restarting the agent when a second repo is added.* Rejected: the restart is the disruption this removes.
2. *Always in the task folder.* Chosen. Cost: the repo's settings and hooks don't apply on their own (Claude Code reads settings only from the folder it started in), so wisp provides them; the repo's `CLAUDE.md` and skills load the first time the agent works in the repo (Claude Code does this natively); git needs `cd <repo>` or `git -C <repo>`.

**Task settings.**
1. *One hand-written shared file* (today's `[task] claude_settings`). Rejected: kept in sync by hand, applies one set of repos' rules to tasks in other repos, and every repo's hooks reference `$CLAUDE_PROJECT_DIR/.claude/hooks/...`, which resolves to the task folder.
2. *Merge every repo's settings and let all hooks fire everywhere.* Rejected: it's the cross-repo blocking we're removing.
3. *A wisp router hook that runs each repo's hooks and permission rules only for work in that repo.* Chosen.

**Migration.**
1. *Move everything now with `wisp migrate`.* Chosen: one layout to support afterwards.
2. *Move each workspace on its next resume.* Rejected: two layouts until every workspace is resumed.
3. *Leave old workspaces until removed.* Rejected: the old code stays for weeks.

**New tasks started by an agent.**
1. *Start idle; the user drives it.* Rejected: every new task waits on the user.
2. *Start with a brief.* Chosen.

**The outcome line.**
1. *wisp fetches the Linear ticket's title.* Rejected: wisp would need a Linear API key, and ticket titles often name a symptom ("export button does nothing on an empty list") rather than an outcome.
2. *The agent writes it.* Chosen: agents already read the ticket, and can phrase what done looks like.

**Vocabulary.**
1. *Task + workspace (today's words).* Rejected: once everything is a task, "workspace" names nothing you act on alone.
2. *Workspace (the container) + member (each repo in it).* Rejected: "workspace" would change meaning against the ERD, map, README and history, says "a place" where the design is about units of work, and is overloaded (Slack, Linear, VS Code); "member" names a relationship, not a thing.
3. *Task + repo (for the part).* Rejected: "repo" then means two things, and "remove the frontend repo" reads like deleting the repository.
4. *Task + worktree.* Chosen: a task holds at most one worktree per repo and each part is exactly one worktree, so the part needs no noun of its own; its setup, database and windows are the worktree's.

## Vocabulary

- **Task**: the unit of work. A name, a folder, one tmux session (agent at the folder's top), one port block, an outcome line, settings and an event history. Created, picked, archived, renamed, removed.
- **Worktree**: one repo's git worktree in a task, at `<task>/<repo>`, on a branch named after the task, with its setup runs, database and `<repo>:*` windows. A task has at most one per repo. Addressed `<task>/<repo>`.
- **Repo**: the repository itself, its main checkout (`~/work/backend`). `--repos frontend` names repos to make worktrees of.
- "Workspace" is retired everywhere: README, help, picker, messages, the skill, and the code. In the code a `Task` holds `Worktree` records (the `sessions` and `workspaces` tables are renamed to match by a migration); git operations stay in the `worktree` package. Long-lived places such as `bench` are tasks with an open-ended outcome line.

## Design

### 1. Tasks and layout

```
~/.wisp/tasks/
├── sort-tags/
│   ├── .claude/settings.json   ← generated by wisp (section 4)
│   ├── BRIEF.md                ← only for a task started with --brief
│   └── backend/                ← worktree, branch sort-tags
├── fix-login/
│   ├── backend/
│   └── frontend/
└── .trash/
```

- Config key `tasks_dir`, default `~/.wisp/tasks`. `worktree_dir` is now only the old root, read by `wisp migrate` and to finish purging the old trash.
- Config and state stay in `~/.config/wisp` and `~/.local/state/wisp`.
- The tmux session is named after the task. Agent windows (from `[[windows]]`, recognised as today) open once, in the task folder; every other window opens per repo as `<repo>:<window>`; setup runs in `<repo>:setup`. This is today's task layout, now used for every task.
- A task name must not be a repo's name (today's rule stays, for the same reason it exists now: it avoids confusing `<task>/<repo>` addressing).

### 2. Commands

Addressing: `<task>` for the whole task; `<task>/<repo>` for one repo in it. Inside a task (the current folder is in it), a bare `<repo>` works for per-repo commands, and commands that take a task default to the current one. The old `repo/name` order is refused with a hint giving the new form.

| Command | Behaviour |
|---|---|
| `wisp add <task> [base-ref] [--repos a,b] [--brief <file>] [--no-attach]` | Creates the task with the repo you're in (or `--repos`), or adds repos to an existing task. Inside a task, `wisp add --repos x` adds to the current task. |
| `wisp remove <task>` | Removes the whole task (today's `--task`). |
| `wisp remove <task>/<repo>` | Removes one repo; removing the last repo removes the task. Checks for unsaved work unchanged. |
| `wisp setup <task>[/<repo>]` | Reruns setup for that repo, or every repo in the task. `--wait` blocks until it finishes. |
| `wisp info [<task>[/<repo>]]` | The task (repos, windows, agents, setup, who started it), or one repo. |
| `wisp list` | One row per task, with its repos and outcome line. |
| `wisp about [<task>] "<outcome>"` | Sets the task's outcome line (section 8); `--clear` removes it. |
| `archive`, `resume`, `rename`, `prune`, `pick`, `jump`, `explain` | Act on tasks, as they do on tasks today. |
| `wisp migrate` | Section 7. |

**Finding a repo** for `--repos x`, in order: the repo the current folder is in; a folder named `x` beside it; a folder named `x` beside the main checkout of any repo already in the task (so `~/work/frontend` is found from a task holding backend); the main checkout of any other task's `x`. A repo that can't be found is an error naming where wisp looked.

**Run by an agent.** wisp treats a command as an agent's when `CLAUDECODE=1` is set (Claude Code sets it in its tool shells; verified). Then:
- `add` never attaches or switches a client, as if `--no-attach` were given.
- `archive`, `rename`, `resume`, `pick`, `migrate`, and `remove <task>` (whole task) are refused: "agents can't do this; ask the user".
- `add` works on the agent's own task (adding repos) or a new name (a new task). A name that's another task's, running or archived, is refused ("trim-logs already exists; ask the user"): adding to it would resume it or change someone else's work. `--brief` is only for a new task.
- `remove <task>/<repo>` is allowed only for a repo whose `repo_added` event (section 5) was made by this task's agent; the usual unsaved-work checks apply, never forced.
- `about` is allowed for the agent's own task only.
- `add` prints what the agent needs: the repo's folder, its setup window, and `wisp setup --wait <repo>`.

**Picker focus.** prefix + s opens the picker with the task you came from selected (wisp already records it as `@ws_pick_prev`), opening its group if it's collapsed. From a session that isn't a task, the first row is selected, as now. Today the picker always resets to the first row.

**`--brief <file>`.** wisp copies the file to `<task>/BRIEF.md` and starts the task's first agent window with the brief's text as its first prompt. Without `--brief` the agent starts idle, as today.

### 3. Who did it

Every command that changes a task records an actor: `user`, or `agent` with the task and pane whose agent ran it (from `CLAUDECODE` and `TMUX_PANE` → the pane's `@ws_pane`). This goes into the event log (section 5); `wisp info` shows who started a task.

### 4. Task settings and the hook router

wisp writes `<task>/.claude/settings.json` when it creates the task, and again on resume and migrate (so changes to the task-level file reach existing tasks). It contains:

- the task-level settings from `[task] settings` (a settings file applied to every task, whatever repos it holds), and
- one wisp router entry for each of `PreToolUse` and `PostToolUse`, matching every tool: `wisp _hook PreToolUse`, `wisp _hook PostToolUse`.

The key is new on purpose. Today's `[task] claude_settings` meant a hand-kept merge of every repo's rules, symlinked into task folders; reading it as task-wide settings would bring back the cross-repo blocking. If it's set, wisp warns that it's ignored and names `[task] settings`. (It's commented out in the user's config today.) A task folder whose `settings.json` is a symlink gets it replaced by the generated file.

The file doesn't change when repos are added or removed: the router reads the task's repos on every call. (So it doesn't matter whether Claude Code re-reads hooks mid-session.)

**On each call, the router:**
1. Reads the hook input from stdin and finds the task from `cwd`.
2. Works out which repo(s) the call is about:
   - file tools (`file_path`, `notebook_path`, Glob/Grep `path`): the repo whose folder holds the path;
   - Bash: the repo whose folder holds `cwd` (Claude Code carries `cd` over between calls); if `cwd` is the task folder, the repos whose folder names appear as path segments in the command (`git -C backend`, `cd frontend &&`);
   - anything else (MCP, web, subagents), or no match: no repo.
3. For each repo, reads `<repo>/.claude/settings.json` from that worktree (so rules follow the branch), selects the event's hooks whose matcher matches `tool_name`, and runs them with the original input on stdin, `cwd` and `CLAUDE_PROJECT_DIR` set to the repo's folder, honouring each hook's `timeout`.
4. Combines results: a hook exiting 2 blocks the call (its stderr is returned, prefixed with the repo); JSON decisions combine deny > ask > allow; `additionalContext` is concatenated.
5. On `PreToolUse`, if no hook decided, applies the repo's `permissions.deny` then `permissions.allow` rules and returns `deny` or `allow` (Claude Code accepts a hook's permission decision; settings' own deny and ask rules still win). The repos use `Bash(cmd)` and `Bash(prefix:*)` today; `Read`/`Edit` path rules are relative to the repo.
6. Records every block in the event log (section 5).

**What doesn't carry over** from repos: hooks for events not tied to a tool call (`SessionStart`, `UserPromptSubmit`, `Stop`, …), and hooks on tools not tied to a repo (backend's reminder to load the `/linear` skill before writing to Linear is one). Put any of these in the task-level file to keep them.

**Failure modes.** A repo whose settings file can't be parsed blocks that repo's calls, naming the file (its guardrails can't be checked). A router error of its own (bad input, a crash) lets the call through, logs it to `~/.local/state/wisp/logs/hook.log` and records an event: a router bug mustn't stop all work.

**Skills and `CLAUDE.md`** need nothing from wisp: Claude Code loads a subfolder's `.claude/skills` and `CLAUDE.md` the first time the agent reads or edits a file there, and prefixes skills whose names clash with their folder (`/backend:deploy`). They don't load with Claude Code's sandbox on.

### 5. The event log

A new table, never deleted by remove (no foreign keys to rows remove deletes):

```
events(id, at, kind, task, task_id, repo, actor, actor_task, actor_pane, detail JSON)
```

Kinds: `task_created`, `about_set` (the new line), `repo_added`, `repo_removed`, `task_archived`, `task_resumed`, `task_renamed`, `task_removed`, `setup_finished` (exit code, duration), `hook_blocked` (event, tool, hook command, repo, target path or command), `router_error`, `migrated`.

Status changes (`status_events`) gain a `task` column, so they still mean something after the task is removed, and are kept 90 days instead of 7.

This is enough for the metrics design to compute, later:
- utilization: time each task's agents spend working, waiting on the user, done and idle; tasks in flight; tasks started by agents vs the user; repos per task;
- friction: hook blocks by hook and repo; setup failures and duration; how long agents wait on the user; repos added mid-task.

### 6. The skill

Kept in the wisp repo and embedded in the binary; `wisp install-hooks` installs it to `~/.claude/skills/wisp/SKILL.md` (and updates it; it won't overwrite a file that isn't wisp's). It's written for agents (follow `mattpocock-skills:writing-for-agents`) and covers:

- Where you are: a task folder, one folder per repo, each on a branch named after the task; run git inside a repo folder.
- Adding a repo: `wisp add --repos <repo>`, then `wisp setup --wait <repo>` before relying on it; say in your reply what you added and why. Removing a repo you added by mistake: `wisp remove <task>/<repo>`.
- Starting a task for separate work you discover: name it after the Linear ticket if there is one, else a short slug; write a brief (what you found, where, what done looks like); `wisp add <name> --repos <repo> --brief <file>`; say so in your reply.
- Your resources: each repo's database (backend's `appdb_<task>`), the task's ports from `WISP_NUMBER`, `wisp info`, setup output in `<repo>:setup`; on a setup failure, read the window, fix the cause, `wisp setup <repo>`.
- The outcome line: once you understand the goal (usually after reading the ticket), run `wisp about "<outcome>"`: one line, what done looks like, not the ticket's title. Update it if the goal changes.
- Your status: the user sees it in the picker; finishing marks you done, asking marks you as needing them.
- Never: archive, remove, rename or resume tasks; switch the user's terminal or open the picker; kill sessions or windows you didn't open; touch another task's folder.

### 7. `wisp migrate`

Moves every workspace from the old layout into `tasks_dir`. Without `--yes` it prints the plan and changes nothing.

The user runs it; agents can't (section 2). It's safe to run again: each run moves what's left.

For each lone workspace (`<worktree_dir>/<repo>/<name>`) and each task (`<worktree_dir>/<name>`):
1. Skip it, saying why, if any of its agents is mid-turn (`working`) or waiting on the user (`needs_you`): stopping it would lose the turn or the pending question.
2. If its session is running, save its snapshot and stop it (as archive does, without marking it archived).
3. Move the folder to `<tasks_dir>/<name>/<repo>` (or the task folder to `<tasks_dir>/<name>`), and run `git worktree repair` so the repo and worktree point at each other again.
4. Update the records: path, folder, `is_task`, session name.
5. Link Claude's conversation folder for the new agent folder (the task folder) to the old one, as `wisp rename` does, so agents resume their conversations.
6. Write the task's settings (section 4).
7. If it was running, rebuild its session, as `wisp resume` does; agents resume.
8. Record a `migrated` event.

Also:
- Two lone workspaces with the same name in different repos would become one task: migrate stops and asks rather than merging them. (None exist today.)
- The old trash's entries move into the new trash.
- Folders under `worktree_dir` that wisp doesn't manage are left in place and listed.
- Run from inside a task's session, that task goes last, and a detached process (the pattern `remove` uses for its own window) stops, moves and rebuilds it, then switches the terminal back to it. Its agents resume like any other's. A Claude Code session the user started by hand in that folder (as `ws` has today) isn't wisp's to resume: migrate says to restart it in the new folder.
- Afterwards it tells the user to delete `worktree_dir` from their config.

**Until everything is migrated**, the new binary keeps, for old-layout records: the status hooks, the status line, showing them in `wisp list` and the picker, and `migrate`. Every other command on one refuses with "run wisp migrate first". The old-layout code goes once nothing uses it (the user migrates right after installing, so that's the same change).

### 8. The outcome line

A task has an optional one-line outcome, stored on its session row (`about`).

- **Set by:** `wisp about "<outcome>"` (the agent, per the skill, or the user); `wisp add --about "<outcome>"`; a brief's first line, when the task starts with `--brief` and no `--about`.
- **Shown:** after the name in the picker's list and in `wisp list`; in full in `wisp info`. Searching in the picker matches it.
- **When it's empty:** the picker and list show the first agent's conversation title instead, dimmed, so the line is rarely blank. Migrated tasks start empty and show that fallback until an agent sets one.
- Every change records an `about_set` event (section 5).

## Left to the builder

- `wisp list --json`'s new shape (one object per task with a `repos` array) and any consumer of the old shape.
- How long an outcome line may be before the picker truncates it, and how `wisp list` fits it.
- How the brief's text is passed to the agent command (argument or stdin), for agents other than Claude.
- Exactly which Bash commands name a repo folder (section 4, step 2); keep it conservative.
- Hook timeouts and running a repo's hooks in parallel or in order (in order matches Claude Code).
- The skill's wording, within section 6.

## Calls made in writing this up (check these)

- `migrate` skips tasks with an agent waiting on you, as well as one mid-turn; run it again once they're done.
- Old-layout workspaces only get status, display and `migrate` from the new binary.
- An agent can't `add` into another existing task, even an archived one with the name it wanted.
- The task-wide settings key is `[task] settings`; the old `claude_settings` is ignored with a warning.
- `<task>/<repo>` addressing, matching the folder layout; the old `repo/name` order is refused with a hint.
- `wisp remove <task>` removes the whole task without `--task`.
- wisp itself enforces the agent limits when `CLAUDECODE=1` is set, not just the skill. A `!wisp …` you type inside Claude counts as an agent's too.
- Repo hooks on tools not tied to a repo (MCP, web) don't run; backend's Linear-skill reminder is the one affected today.
- Status changes kept 90 days; the event log kept forever.
- `worktree_dir` becomes the old root only; `tasks_dir` defaults to `~/.wisp/tasks`.
- The brief is kept in the task folder as `BRIEF.md`.
- An empty outcome line falls back to the first agent's conversation title, dimmed; a brief's first line becomes the outcome when no `--about` is given.
- A repo's unreadable settings block its calls; a router bug lets calls through.
