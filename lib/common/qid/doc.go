// Package qid owns the qid type and the typed ids built on it.
//
// A qid is `qid::<entity>:<uuidv7>`: an empty reserved part, a lowercase entity
// name, and a lowercase hyphenated UUIDv7. Parse accepts only that spelling.
// Of[E] is a qid of one entity, so a task id cannot be passed where a pane id is
// wanted.
//
// A display id is the base32 of a qid's last 5 bytes, 8 lowercase characters.
// Before qids, every id was such a string. For a new qid the display id is 40
// random bits, as NewDisplayID makes.
//
// A task, worktree, pane or agent is stored under its qid, with its display id in
// the display_id column beside it.
// Run is the entity of a workflow run's id, and Event of an event's.
// `wisp explain` prints and accepts a pane's display id; a task's display id
// reaches scripts as WISP_TASK_DISPLAY_ID; tmux tags set before migration 16
// hold display ids. Tasks are still named by name.
//
// FromLegacy maps an old 8-character id to its qid: the row's time in bytes 0-5,
// the id's 5 bytes twice in bytes 6-15, then the version and variant bits. Its
// output is fixed by migration 16, which stores it. Never change it; the golden
// tests in legacy_test.go pin it.
//
// FromSeq makes the qid of a row from its place and time: the time in bytes
// 0-5, the place in the 74 bits left. Migration 22 stores it as each old
// event's id, so its output is fixed too, and pinned the same way.
// FromEntitySeq is FromSeq for an entity named at run time, for SQL's
// wisp_seq_qid; migration 23 stores it as each old setup run's id
// (SetupRun, setup_run).
package qid
