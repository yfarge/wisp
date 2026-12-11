// Package skills links each repo's Claude Code skills into its task's
// folder. Claude Code looks for skills only in the folder a session starts
// in and its parents, and a task's agent starts in the task's folder, so
// <task>/.claude/skills/<name> links to <task>/<repo>/.claude/skills/<name>
// for each skill of each worktree. Reconcile is the one entry: every
// command that changes a task's worktrees calls it, and it brings the
// links in line with them. It knows nothing of wisp's store: the caller
// gives it the task's folder and worktrees.
package skills
