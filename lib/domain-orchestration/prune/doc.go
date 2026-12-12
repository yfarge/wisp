// Package prune will own wisp prune, which reuses archive and remove. It
// needs no workflow of its own (Decision 17): wisp prune runs wisp
// archive and wisp remove, one per answer, so each answer is a run of
// its own. In stage 7b it becomes a chore the daemon runs.
package prune
