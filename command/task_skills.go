package command

import (
	"fmt"
	"os"
	"slices"
	"strings"

	taskskills "wisp/lib/domain-task/skills"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// linkTaskSkills links the skills of a task's worktrees into its folder
// (skills.Reconcile), the repos taken in the order they joined the task.
// It says on stderr what failed, always, and which skills it didn't link
// (a clash, or something else at the name) when reposChanged, as after
// add, remove and migrate, or when a link changed: a resume that changes
// nothing stays quiet. It never fails the command. A record from the old
// layout is its own folder: nothing is linked.
func linkTaskSkills(folder string, members []*task.Worktree, reposChanged bool) taskskills.Result {
	repos := skillRepos(members)
	if folder == "" || len(repos) == 0 {
		return taskskills.Result{}
	}
	res := taskskills.Reconcile(folder, repos)
	lines := res.Errors
	if reposChanged || res.Changed > 0 {
		lines = slices.Concat(res.Skipped, res.Errors)
	}
	for _, line := range lines {
		fmt.Fprintf(os.Stderr, "wisp: %s\n", line)
	}
	return res
}

// skillRepos are a task's worktrees as skills.Reconcile takes them: in the
// order they joined the task, and only those in a task's folder.
func skillRepos(members []*task.Worktree) []taskskills.Repo {
	ws := slices.Clone(members)
	slices.SortStableFunc(ws, func(a, b *task.Worktree) int { return a.CreatedAt.Compare(b.CreatedAt) })
	var repos []taskskills.Repo
	for _, w := range ws {
		if w.InTask {
			repos = append(repos, taskskills.Repo{Name: w.RepoName, Path: w.Path})
		}
	}
	return repos
}

// linkEveryTaskSkills runs linkTaskSkills for every task, so tasks made
// before wisp linked skills get theirs, and says which tasks' links
// changed. With no database yet there are no tasks, and none is made.
func linkEveryTaskSkills() {
	if _, err := os.Stat(sqlite.DefaultPath()); err != nil {
		return
	}
	st, err := openStore()
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: not linking the tasks' skills: %v\n", err)
		return
	}
	defer st.Close()
	all, err := task.List(st)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: not linking the tasks' skills: %v\n", err)
		return
	}
	byTask := map[task.ID][]*task.Worktree{}
	var ids []task.ID
	for _, w := range all {
		if byTask[w.TaskID] == nil {
			ids = append(ids, w.TaskID)
		}
		byTask[w.TaskID] = append(byTask[w.TaskID], w)
	}
	slices.SortFunc(ids, func(a, b task.ID) int {
		return strings.Compare(byTask[a][0].TaskName, byTask[b][0].TaskName)
	})
	for _, id := range ids {
		first := byTask[id][0]
		if res := linkTaskSkills(first.Folder, byTask[id], false); res.Changed > 0 {
			fmt.Printf("wisp: linked %d %s in %s\n", res.Linked, plural(res.Linked, "skill", "skills"), first.TaskName)
		}
	}
}
