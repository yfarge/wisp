# When a workspace is stale

Type: grilling
Status: resolved

## Question

A workspace is a slot rather than a branch, so its branch merging doesn't make it stale. When is a workspace stale, and how should `ws` offer to clean it up?

- Possible signals: last activity, no running Claude, a missing directory, a detached HEAD with nothing to commit.
- The prune command: a minimum age and a dry run, as Worktrunk has.
- Worktrees with no workspace record: 57 in the backend and 35 in the frontend (counted 2026-12-05), left over from `wt`, plain `git worktree add`, or similar. Should `ws` take them over as workspaces, list them for pruning, or ignore them?
- What removing cleans up: the session, the worktree, the `appdb_<name>` database (dropped `WITH (FORCE)` by the backend remove script, per [How ports and databases are kept apart](09-ports-and-databases.md)), the number and the state rows.
- An **archive** state, as agent-deck has: stop the session, keep the record and the worktree, hide it from the default list, and bring it back with resume. A merge never triggers it. Is archive the default way to put a workspace away, with remove kept for good?
- Tasks, from [Names, tasks and task folders](17-names-and-tasks.md): removing one workspace of a task needs the qualified name, and `--task` removes them all. When the last workspace leaves, the task folder and its session go too.

## Answer

**A workspace untouched for 30 days with no session is *dormant*. Archive is the usual way to put it away. Remove is permanent and refuses to lose work. `ws prune` brings both together, and the import adopts every unrecorded worktree as archived so cleanup goes through the same checks.**

**What `ws` found on 2026-12-07** (read-only):
- **30 records.** 13 are in use, with a session and a Claude and last commits 0 to 19 days old. 14 have no session, with last commits 6 to 123 days old. Several of those still hold uncommitted work, such as `skip-empty` with 69 changed files. 3 point at empty folders: backend `incident-347`, backend `add-search-filters`, and frontend `summary-page-redesign`.
- **83 worktrees with no record.** 53 are backend, 28 frontend and 2 tools. 80 are under `~/worktrees/<repo>/`, 2 are Claude's own `.claude/worktrees`, and 1 is in a Claude scratchpad.
  - 2 have missing folders, so `git worktree prune` would clear them.
  - 9 have uncommitted changes and 8 have unpushed commits. About 29 are on branches that were never pushed, and only 9 are merged into `main`.
  - Median last commit: 16 days in backend, 46 days in frontend. 20 are more than 60 days old.
- **Disk.** `~/worktrees` is about 395 GB in apparent size, overstated by pnpm's APFS clones. The disk is 69% full, with 276 GB free.

**Words:**
- **Dormant:** no session and no activity for 30 days. A merged branch plays no part, because a workspace is a slot. *Stale* stays reserved for setup.
- **Last activity:** the latest of any pane status change, any focus, or any commit in the worktree, stored in `ws.db`. The status hooks see every turn and focus, and commits cover work done outside `ws`.

**Archive, the usual way to put a workspace away:**
- `ws archive` saves what restore needs, then stops the session.
- It keeps the worktree, the record, the database and the number.
- The workspace is hidden from the default list. `ws resume` brings it back.
- Nothing archives on its own, and a merge never triggers it.

**Remove, for good:**
- `ws remove` stops the session and runs the lifecycle hooks. The backend remove script drops `appdb_<name>` `WITH (FORCE)`.
- It removes the git worktree **and its folder**, so a record can't point at an empty folder again.
- It frees the number and deletes the state rows.
- The branch is kept. `--delete-branch` deletes it, and only if it's merged.
- It refuses to lose work: no removal with uncommitted changes or with commits on no remote, unless you pass `--force`.

**Prune:**
- `ws prune` lists dormant workspaces with their state: uncommitted changes, unpushed or never-pushed commits, age, and disk size marked "about". It offers to archive or remove each one.
- It's a dry run unless you pass `--yes`. `--older-than` changes the 30 days.
- Disk size is measured only here, not in the list: `du` is slow, and pnpm's clones overstate what removal frees.
- This is Worktrunk's minimum age and dry run, plus a check for work that would be lost.

**Broken records and unrecorded worktrees:**
- The import flags records whose worktree is missing, and `ws prune` offers to remove them. Nothing can be rebuilt from them, since their branches aren't recorded. `git worktree prune` clears git's side.
- The import adopts every worktree under `~/worktrees/<repo>/` as an **archived** workspace, with no session, no setup and no number. They're visible, nothing runs, and cleanup goes through `ws prune`'s checks.
- Worktrees elsewhere, such as Claude's `.claude/worktrees` and scratchpads, are left alone.

**Tasks:**
- Archiving applies to a whole task, since it has one session.
- Removing one workspace of a task needs its qualified name, such as `backend/split-billing`. `--task` removes them all.
- When the last workspace leaves, the task folder and its session go too.

**Numbers (changes [How ports and databases are kept apart](09-ports-and-databases.md)):**
- A workspace gets its number at its first setup, using the lowest free number. It keeps the number through archive and resume, and only `ws remove` frees it. Adopted worktrees have none until resumed.
- Ports are one block of 10 per workspace at `20000 + 10 × number`: API +0, consumer +1, Vite +2, Storybook +3, with 6 spare. The main checkout keeps today's ports.
- The old scheme (each service's base port + 10 × number) ran into the shared dev containers' ports at number 60 and the main Vite port at 100. On 2026-12-07 nothing listened between 20000 and 44000. Linear is at 44450, and macOS's temporary ports start at 49152. So numbers can go up to 2,399.

**Glossary:** **Dormant** and **Archived** added. **Number** changed: given at first setup, freed on remove.
