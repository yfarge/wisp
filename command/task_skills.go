package command

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// linkEveryTaskSkills links every task's skills (resume.LinkSkills), so tasks made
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
		if res := resume.LinkSkills(os.Stderr, first.Folder, byTask[id], false); res.Changed > 0 {
			fmt.Printf("wisp: linked %d %s in %s\n", res.Linked, plural(res.Linked, "skill", "skills"), first.TaskName)
		}
	}
}
