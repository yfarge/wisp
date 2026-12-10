// Package qid owns the qid type and the typed ids built on it.
//
// A qid is `qid::<entity>:<uuidv7>`: an empty reserved part, a lowercase entity
// name, and a lowercase hyphenated UUIDv7. Parse accepts only that spelling.
// Of[E] is a qid of one entity, so a task id cannot be passed where a pane id is
// wanted.
//
// A display id is what people type and read: the base32 of a qid's last 5 bytes,
// 8 lowercase characters. Before qids, every id was such a string. For a new qid
// the display id is 40 random bits, as NewDisplayID makes.
//
// A task, worktree, pane or agent is stored under its qid, with its display id in
// the display_id column beside it; what people see and type is the display id.
//
// FromLegacy maps an old 8-character id to its qid: the row's time in bytes 0-5,
// the id's 5 bytes twice in bytes 6-15, then the version and variant bits. Its
// output is fixed by migration 16, which stores it. Never change it; the golden
// tests in legacy_test.go pin it.
package qid
