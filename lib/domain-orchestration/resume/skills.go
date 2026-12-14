package resume

import (
	"fmt"
	"io"
	"slices"

	"wisp/lib/domain-task/skills"
	"wisp/lib/domain-task/task"
)

// LinkSkills links the skills of a task's worktrees into its folder
// (skills.Reconcile), the repos taken in the order they joined the task.
// It says on out what failed, always, and which skills it didn't link (a
// clash, or something else at the name) when reposChanged, or when a link
// changed: a run that changes nothing stays quiet. It never fails. A
// record from the old layout is its own folder: nothing is linked.
func LinkSkills(out io.Writer, folder string, ms []*task.Worktree, reposChanged bool) skills.Result {
	ws := slices.Clone(ms)
	slices.SortStableFunc(ws, func(a, b *task.Worktree) int { return a.CreatedAt.Compare(b.CreatedAt) })
	var repos []skills.Repo
	for _, w := range ws {
		if w.InTask {
			repos = append(repos, skills.Repo{Name: w.RepoName, Path: w.Path})
		}
	}
	if folder == "" || len(repos) == 0 {
		return skills.Result{}
	}
	res := skills.Reconcile(folder, repos)
	lines := res.Errors
	if reposChanged || res.Changed > 0 {
		lines = slices.Concat(res.Skipped, res.Errors)
	}
	for _, line := range lines {
		fmt.Fprintf(out, "wisp: %s\n", line)
	}
	return res
}
