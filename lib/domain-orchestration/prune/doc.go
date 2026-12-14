// Package prune is wisp prune's plan, which wispd answers (Plan): the
// worktrees with no session untouched for longer than an age, archived or
// not, and those whose worktree is gone (Candidates). It has no workflow
// of its own (the 7b plan's Decision 41): the command asks about each candidate, and
// each answer is an archive or a remove run of its own, which the command
// posts to wispd. wispd never prunes on its own.
package prune
