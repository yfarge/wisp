# Reviewing the wisp implementation against its design

Date: 2026-12-07. Reviewed the `wisp` Go CLI at `~/worktrees/ws/ws`, branch `ws`, from commit `31afe5f` to `94cc81d`. The design is the ws next ERD, the ws-next map and its tickets, and the [background remove design](../design/2026-12-07-wisp-background-remove-design.md).

## Question

Where does the implementation differ from the design, and which parts could cause trouble in normal use? Readability problems count when they make a bug likely or hide one.

## Method

The review ran up to three passes. In each pass, four reviewers read one area each in full, against the design:

- workspace lifecycle: add, remove, rename, tasks, worktrees;
- saved state and restore;
- agent status and hooks;
- the picker and views.

Every finding was checked by tracing the code, and where it was cheap, by a throwaway test against a private tmux server. Real findings were fixed test first: a test that failed, then the fix, then the whole suite. The next pass got a list of what was already settled, and was asked to review those fixes too. The loop stopped at the first pass with no critical or important findings, or after pass 3.

Severity is what a person using wisp gets: **critical** is data loss or a broken core flow; **important** is a wrong result or a stuck state hit in normal use; **minor** is rare, cosmetic, or readability only.

## Outcome

All three passes ran. Passes 1 and 2 still found important problems, and pass 3, the last, found three. All are fixed. The pass-3 fixes are covered by tests but weren't reviewed again. There are 17 commits from `31afe5f` to `94cc81d`, local only.

| Pass | Important findings fixed | Commits |
|---|---|---|
| 1 | remove stopped a task's other servers; remove from a task's own window died mid-way; hooks inherited the caller's workspace variables; the picker couldn't remove a task; a main checkout could be trashed; a failed ws→wisp move opened an empty database; `resume --all` restored older crashes; a failed rebuild dropped planned agents; a time zone change wiped resume records; passing through the picker marked agents seen; a new conversation kept the old title | `3b3a314` `d747bf6` `2f52bfd` `55750ae` |
| 2 | the picker couldn't remove a workspace whose worktree was gone; a task named like a repo could delete that repo's worktrees | `9470a86` `b4bb12c` `196b002` `2d1f6fb` `a0cf8f1` |
| 3 | `add` made a new branch when only origin had it; a client that reached the picker with `tmux attach` couldn't leave; restore typed `[[windows]]` commands started through node instead of running them | `a2fe72c` `87387ed` `108f7d4` `192247e` `02418b7` `9b60d01` `4494e7e` `94cc81d` |

The pass-3 fix for failed tools adds a `PostToolUseFailure` hook, so `wisp install-hooks` has to run again. It was run on 2026-12-07.

## Decisions

Yousef decided two questions on 2026-12-07:

- **"Needs you" after an approval stays as it is.** An approved prompt keeps its "!" while the tool runs, until the turn ends. Clearing it earlier depends on what `claude agents` reports right after an approval, which wasn't verified, and a wrong fix could hide a prompt that really is waiting.
- **Tasks stay explicit.** Same-named workspaces don't form a task on their own. A task exists only when made with `--repos` or by `wisp add <task>` from another repo. This departs from the ERD, which suggested grouping by name.

Calls made during the review, and their cost if wrong:

- `add` fetches `origin/<branch>` before making a new branch: about 0.3 s more per new branch. A branch origin has deleted isn't revived from a stale local copy.
- A `[[windows]]` command with shell syntax, such as `cd web && pnpm dev`, still isn't recognised after a crash, so it's typed rather than run.
- Removing a task keeps its folder when the folder holds work that isn't the task's.
- If an `after-*-remove` hook fails, the background delete waits for the next `wisp add` or tmux start.
- Pressing Esc to stop a tool doesn't count as the agent working again.
- The picker uses the client it recorded only while that client is still on the picker.
- `add` forgets a worktree registration whose folder was deleted by hand, so `--delete-branch` on such a workspace still keeps the branch.

## Left as known minor issues

- `--delete-branch` silently keeps the branch when the worktree is already gone.
- Window icons don't follow a pane moved to another window.
- If the one-time ws→wisp state move fails, every hook fails until the old database is fixed.
- Prefix + L can land back in the picker when nothing else qualifies.
- A workspace whose worktree is gone isn't shown as gone in `list`, `info` or the picker.
- Enter on a stopped workspace with many agents can switch about 2 s late.
- From passes 1 and 2: archived members of a task stay archived when it gets a new one; database name collisions; repo names with `.`; state, status and picker minors listed in the ledger below.

## Appendix: the review ledger

The working record, as kept during the review. IDs are by area: A lifecycle, B state and restore, C status, D picker.


## Pass 1 (launched)
### A (lifecycle) reported 15: A1 stopListeners kills task siblings' servers (imp); A2 remove from own repo window in task kills itself mid-cleanup (imp); A3 _cleanup output to /dev/null, failures silent (imp); A4 hooks inherit caller WISP_NUMBER (imp); A5 picker x can't remove a task (imp); A6 Trash moves a main checkout (.git dir) incl. other branches (imp); A7 add to archived task leaves old members archived; A8 db_name collisions/63-byte/template; A9 repo names with '.' break SessionExists; A10 add.go repo key differs from repoOf; worktree before record; A11 CreateIn silently adopts existing path; A12 gitUnsaved fails open; A13 purge lock race; A14 session killed after trash; task folder RemoveAll; A15 auto-task by same name not implemented
### D (picker/views) reported 14: D1 switchVia fails when prev session gone (removed/archived) - Enter stuck (imp, proven); D2 last session becomes _wisp when target==prev (imp, proven); D3 task rows: remove/setup/info/explain reject task names (imp, proven; dup of A5); D4 running setup shown as failed + s offered (imp, proven); D5 s without session runs setup hidden & concurrent; D6 picker --force skips dirty recheck; detached HEAD; D7 task setup badge combined across repos; D8 Branch() with relative gitdir; D9 picker keeps old db after db restore; D10 restart kills in-flight actions (SIGPIPE); D11 create into existing task switches to wrong session; D12 -v stripped after --; D13 two clients share picker opener; D14 help/completion drift
### B (state/restore) reported 16: B1 failed ws->wisp move starts empty db, never retries (imp, proven); B2 resume --all restores sessions from older crashes (imp, design); B3 resume X failing after rebuild marks agents tried but never starts them (imp); B4 base-index 1 breaks SetupSession (imp, proven); B5 TZ change wipes resume records (ps lstart local time) (imp, proven); B6 db restore races hooks -> empty db (proven stress); B7 -r/--resume optional value swallows next flag; variadic --add-dir; B8 _watch-agent 3s single check; B9 send-keys ';' and leading '-'; B10 dedupe ranks by detach time; B11 rebuild splits register stray panes; B12 renamed session MarkGone by name; B13 setup log_path not rewritten after move; B14 DSN unescaped # ?; B15 damaged-db message only at migrate; B16 first-run import unlocked
### C (status) reported 12: C1 pane seen marks done->idle on picker pass-through (imp, proven); C2 SessionStart keeps old title/recap/prompt (imp, proven); C3 subagent PostToolUse clears needs-you (imp, medium); C4 learnAgent overrides hook session id (low conf); C5 check corrections never notify (needs_you via check); C6 failed mood prefix; C7 Set not CAS; C8 claude -p inside pane reports on outer pane; C9 set-resume --clear undone; C10 bash-mode records as prompts; C11 stale tmux_pane rows; C12 set-resume --pane message
## Pass 1 triage (re-graded by effect)
FIX (important): A1, A2+A14(order: stop session before trash), A3, A4, A5+D3 (picker remove --task, setup per member; README sentence), A6, D1, D2, D4, B1, B2, B3, B5, C1, C2, C5
FIX (cheap minor, correctness): C6 failed mood prefix, D8 Branch relative gitdir, A12 gitUnsaved fail closed, D12 -v after --
DEFER (ruled): B4 base-index (user has base-index 0; portability only); C3 subagent PostToolUse (needs agent_id fact in hook input; medium conf); C4 learnAgent vs hook (low conf, ERD open fact)
DEFER (minor): A7 A8 A9 A10 A11 A13 A15(design: explicit tasks - note to user) B6 B7 B8 B9 B10 B11 B12 B13 B14 B15 B16 C7 C8 C9 C10 C11 C12 D5 D6 D7 D9 D10 D11 D13 D14
## Pass 1 fixes
Area A committed (see git log): A1 A2 A3 A4 A5+D3 A6 A12 A14.
Ruling: A14 kill-before-trash has no test — what it prevents (processes writing into the moved folder) races with signal delivery; verified by trace — cost if wrong: a stray write lands in .trash and purge retries it.
Ruling: A14 task folder stays os.RemoveAll, not trashed — its worktrees are trashed one by one first, so it holds only the .claude link and stray files — cost: a big stray file in the task root is deleted in the foreground.
Ruling: A3 failure shows via tmux display-message -d 0 (stays until a key) — a 750ms flash would be missed — cost: the status line holds the message until a key.
Ruling: D3 README corrected (archive/resume/rename take a task name; setup/info take a repo's full name) rather than teaching setup/info/explain task names — the picker, the main user of setup on a task, now runs it per repo — cost: typing `wisp setup cache-tab` still errors (with a clear message).
Ruling: A12 a worktree whose HEAD git can't count (unborn branch) is refused without --force — fail closed — cost: one extra --force in a rare case.
Ruling: A4 drops only the variables Vars sets (WISP_NAME/REPO/WORKTREE_PATH/SESSION_NAME/NUMBER/OLD_NAME); settings such as WISP_TMUX_SOCKET pass through.
Area D committed: D1 D2 D4 D8 D12 (+ WindowExists exact target).
Area B committed: B1 B2 B3 B5.
Ruling: B2 filters at read time in restorable (newest dead server's snapshots only), not in MarkGone — resume --all can run before any 5 s check marks anything — cost: stale old-server rows stay unstopped in the db (harmless, never restored).
Ruling: B5 keeps old local-time records valid (sameStart converts the UTC time to local) — otherwise the upgrade itself would clear every live agent's record — cost: none known.
Ruling: B1 after the database copy is in place, a failed log/backup move is fatal once; the retry finds the new folder and leaves the rest in the old one (not lost, not moved).
Area C committed: C1 C2 C5 C6.
Installed ~/.local/bin/wisp at 55750ae (scripts unchanged since 31afe5f). Suite green: go vet, go test ./... (incl. sandbox e2e).
## Pass 2 launched: A, B, C, D reviewers (opus, background) with settled-pass2.md; asked to review the pass-1 fixes for regressions.
### Pass 2 B reported: B17 LastDeadServer skipped stopped rows → older crash restored again (minor; FIX, hole in B2); B18 resumeAll attaches to a skipped session → fatal (minor; FIX, cheap); B19 damaged legacy ws.db blocks wisp db restore (minor, first-run only; DEFER); B20 post-copy move failure message wrong (minor, first-run only; DEFER)
### Pass 2 A reported: A16 picker Unsaved errors on a gone worktree → can't remove (IMPORTANT, regression of A12; FIX); A17 task named like a repo → remove --task RemoveAll deletes other worktrees (IMPORTANT; FIX); A18 after-* hooks run in the trashed cwd (minor; FIX cheap); A19 picker Rerun stops at first failing repo (minor; FIX cheap)
### Pass 2 C reported: C13 learnAgent keeps old title on another conversation (minor; FIX cheap); C14 needs_you kept while busy after an approval (imp, medium conf; RULING: defer — rests on unverified claude agents waitingFor behaviour; clearing it risks hiding a real prompt; ask user); C15 check's done notify fires for your own Esc (minor; FIX: check notifies only into needs_you); C16 /resume shows no title until Stop (minor; FIX cheap); C17 NewConversation comment says compaction (readability; FIX)
B17 B18 committed.
### Pass 2 D reported: D15 prev gone → no pass-through though last exists (minor; FIX cheap); D16 target gone → client stranded in via (minor; FIX cheap); D17 Esc with prev+last gone silent (minor; DEFER); D18 = A16; D19 ~ A19 (+ rerun only failed/stale members; FIX); D20 inline setup shows failed (minor; DEFER, overlaps D5); D21 setup state 3 ways (readability; DEFER); D22 key bursts dropped as paste (minor, deliberate trade-off; DEFER); harness leaves /tmp/wisp-sb-* (detached purge writes after cleanup; FIX)
## Pass 2 fixes committed: b4bb12c (harness), 196b002 (A17 A18), 2d1f6fb (A16/D18 A19/D19 D15 D16 + README), a0cf8f1 (C13 C15 C16 C17)
Ruling: C14 deferred to the user — clearing needs-you on busy rests on how `claude agents` reports waitingFor after an approval, unverified here — cost if wrong: an approved prompt keeps "!" until the turn ends.
Ruling: A17 refuses a task named like a repo AND removeTaskFolder skips a folder holding other work — the refusal alone misses tasks made before the fix — cost: a leftover empty-ish folder when it holds stray worktrees.
Ruling: A18 purge starts after the after-hooks; if an after-hook fails (fatal), the purge waits for the next add/tmux-init — cost: trash lingers until then.
Ruling: harness leftovers were a detached _notify (sleeps, then opens the store); bin path now resolved so waitForDetached's pgrep matches /private/var — not a product bug, HOME exists in real use.
Deferred (minor): B19 B20 D17 D20 D21 D22.
Suite green after pass 2 (gofmt, vet, go test ./... -count=1); no /tmp/wisp-sb-* left.
## Pass 3 launched (last): A, B, C, D reviewers (opus, background) with settled-pass3.md. Installed ~/.local/bin/wisp at a0cf8f1.
### Pass 3 reported: A1 remote-only branch made anew (IMP) A2 lone add into a task folder A3 re-add after hand-deleted worktree; C18 elicitation_response/complete → needs you, C19 no PostToolUseFailure, C20 icons on moved panes; D23 attached-to-picker client can't leave (IMP) D24 last=_wisp when nothing to pass through D25 two-line toast D26 missing worktree not shown D27 _ws comments D28 slow resume switches late; B21 [[windows]] via node/shebang typed not run (IMP) B22 ps lstart locale B23 clearExitedOwners race B24 failed move fails every hook
## Pass 3 fixes committed: a2fe72c (A1) 87387ed (A2) 108f7d4 (A3) 192247e (D23) 02418b7 (C18 C19) 9b60d01 (B21) 4494e7e (B22 B23) 94cc81d (D25 D27)
Ruling: A1 fetches origin/<name> before making a new branch (one extra fetch per new branch); a branch origin reports gone isn't revived from a stale tracking ref; offline, the last-fetched copy stands — cost: ~0.3 s more per add of a new branch.
Ruling: A3 forgets only the missing worktree's own registration at add time (not at remove; add knows the repo) — cost: --delete-branch on a gone worktree still silently keeps the branch (deferred).
Ruling: D23 uses the recorded client only while it's on _wisp (checked via list-clients: display-message -c falls back to another client); else switch-client without -c moves the client viewing the picker.
Ruling: C19 PostToolUseFailure with is_interrupt is ignored (your Esc ended the turn) — cost: none known. Needs `wisp install-hooks` rerun to take effect.
Ruling: B21 matches the configured command's words at the end of ps's line (program by base name); a [[windows]] line with shell syntax (cd x && …) still won't match and is typed — cost: such a window is typed, as before.
Ruling: B23 has no test (a millisecond race); verified by trace.
Deferred (minor): A3 --delete-branch on a gone worktree; C20 icons on moved panes; B24 failed ws→wisp move fails hooks (first upgrade only); D24 last=_wisp when nothing qualifies; D26 missing worktree not shown in list/info/picker; D28 slow resume switches late.
The review loop ends: pass 3 is the cap. Pass-3 fixes are TDD-verified (RED→GREEN, suite green), not re-reviewed.
