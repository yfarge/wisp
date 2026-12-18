# Names, tasks and task folders

Type: grilling
Status: resolved
Blocked by: 06

## Question

Workspace names collide between repos, mostly because the same ticket is worked in both. How should `ws` name and identify workspaces, how should it group work that spans several repos, and how does one Claude work across them?

## Answer

**Names are unique per repo, workspaces that share a name form a task, and a task gets a folder with one Claude working across its repos.**

**Names and identity:**
- A workspace is identified by repo plus name. Each repo can have its own `split-billing`.
- The qualified form `backend/split-billing` always works. A bare `split-billing` resolves to the current repo first, then to the only match. If several match, `ws` fails and lists them.
- Behind the name, every workspace has a stable id in the database, and its tmux session is tagged with that id, so a rename can never orphan the session. This is lazyworktree's tag and agent-deck's "Titles are for humans; identity is for machines."
- The repo's short name is its folder name (`backend`, `frontend`, `tools`). `owner-repo` is used only when two repos share a folder name.

**Tasks:**
- Workspaces that share a name across repos form a **task** automatically, with no separate grouping step. `backend/split-billing` and `frontend/split-billing` form the task `split-billing`.
  - *Changed 2026-12-07:* tasks are explicit. A task exists only when made with `--repos`, or by `ws add <task>` from another repo. Workspaces that merely share a name stay apart, so two unrelated `fix-tests` branches don't merge into one session. See the [implementation review](../../../research/2026-12-07-implementation-review.md).
- `ws add split-billing --repos backend,frontend[,tools]` creates the task. A repo can be added to a running task later, such as tools partway through.
- The list shows a task's workspaces together, with a key to jump between them.
- `ws resume split-billing` resumes the whole task.
- Removing needs the qualified name, or an explicit `--task` to remove every workspace in the task, so one command can't remove both by accident.

**Task folders:**
- A task gets a folder holding a real worktree of each of its repos: `~/worktrees/split-billing/backend`, `~/worktrees/split-billing/frontend`. A workspace on its own keeps the current layout, `~/worktrees/backend/X`. Each workspace record stores its own path, so both layouts can exist side by side.
- The worktrees must be real, not symlinks. In a folder of symlinks, Claude never loads the repos' `CLAUDE.md` files.
- One Claude starts at the task folder. Each repo's `CLAUDE.md`, rules and skills load on demand, the first time Claude works in that repo. This is the layout Orca and T3 Code use.

**One session per task:**
- A task has one tmux session, holding a Claude window at the task folder and each repo's other configured windows, named by repo, such as `backend:server` and `frontend:dev`.
- A workspace in a task shares the task's session instead of having its own. Ports, databases and setup stay per workspace.
- For a Claude inside one repo, use `/cd backend` or open an extra window.

**Guardrails in a task folder:**
- Claude Code loads hooks and permission rules only from the folder it starts in. So at a task folder, the repos' hooks (backend's guard and ast-grep checks, frontend's lint hook, tools' SQL checks) and their permission rules don't apply.
- `ws` links a parent config that Yousef writes by hand, such as `~/work/.claude/settings.json`, into each task folder, as Orca and T3 Code carry over the project folder's files. It can call repo hooks as `$CLAUDE_PROJECT_DIR/backend/.claude/hooks/…`, because every task folder has the same layout.
- Verified 2026-12-06: a symlinked `.claude/` folder, or a symlinked `settings.json` on its own, loads in the task folder, and `$CLAUDE_PROJECT_DIR` is the task folder.
- Generating that config from each repo's settings is left for later, in [Rank the features and assemble the spec](16-spec.md). No other tool does it.

**Renaming and the existing names:**
- `ws rename` works like workmux's. It moves the directory and the tmux session, renames the branch only with `--branch`, and checks every possible collision before changing anything.
- The import keeps existing names as they are, including `split-billing-b`. Tidy them afterwards with `ws rename`.

**Archive** (stop the session but keep the record and the worktree) went to [When a workspace is stale](10-workspace-cleanup.md).

**Research:**
- [Workspace naming and lifecycle across tools](../../../research/2026-12-05-workspace-naming-and-lifecycle.md)
- [Claude Code config across repos](../../../research/2026-12-06-claude-code-config-across-repos.md)
