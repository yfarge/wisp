package command

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"wisp/lib/client"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-task/task"
)

// linkEveryTaskSkills links every task's skills (resume.LinkSkills), so tasks made
// before wisp linked skills get theirs, and says which tasks' links
// changed. It reads the tasks through r's wispd (GET /v1/tasks), which
// install-hooks has just installed; a read that fails is a warning.
func linkEveryTaskSkills(ctx context.Context, r client.Reach) {
	c, err := r.Daemon(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: not linking the tasks' skills: %v\n", err)
		return
	}
	all, err := items(ctx, c, client.ReadBudget)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: not linking the tasks' skills: %v\n", err)
		return
	}
	slices.SortFunc(all, func(a, b view.Item) int { return strings.Compare(a.Name, b.Name) })
	for _, it := range all {
		if res := resume.LinkSkills(os.Stderr, it.Folder, worktreesOf(it), false); res.Changed > 0 {
			fmt.Printf("wisp: linked %d %s in %s\n", res.Linked, plural(res.Linked, "skill", "skills"), it.Name)
		}
	}
}

// worktreesOf is it's worktrees as resume.LinkSkills reads them: each
// repo's name, folder and creation time, and whether it is in the task's
// folder (task.Join's InTask), not a record of the old layout.
func worktreesOf(it view.Item) []*task.Worktree {
	ws := make([]*task.Worktree, 0, len(it.Repos))
	for _, r := range it.Repos {
		ws = append(ws, &task.Worktree{RepoName: r.Repo, Path: r.Path, CreatedAt: r.Created, TaskName: it.Name, Folder: it.Folder, InTask: it.Folder != r.Path})
	}
	return ws
}
