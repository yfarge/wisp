package api

import (
	"bytes"
	"net/http"
	"slices"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-task/task"
	"wisp/lib/wire"
)

// linkSkills is POST /v1/skills/link, which install-hooks sends: it links
// every task's skills (resume.LinkSkills), tasks in name order, so tasks
// made before wisp linked skills get theirs. It names the tasks that
// linked something or have a warning, with the lines LinkSkills wrote.
// hooks/install lets the caller (only you), as install-hooks does.
func (d Deps) linkSkills(w http.ResponseWriter, r *http.Request) {
	if err := check.Check(r.Context(), "hooks", "install", check.Facts{}); err != nil {
		d.reply(w, nil, err)
		return
	}
	items, err := d.items(r)
	if err != nil {
		d.reply(w, nil, errs.New(errs.Internal, "failed to list tasks: %w", err))
		return
	}
	all := make([]wire.Task, 0, len(items))
	for _, it := range items {
		all = append(all, TaskOf(it))
	}
	slices.SortFunc(all, func(a, b wire.Task) int { return strings.Compare(a.Name, b.Name) })
	out := wire.SkillsLinked{Tasks: []wire.LinkedSkills{}}
	for _, t := range all {
		var said bytes.Buffer
		res := resume.LinkSkills(&said, t.Folder, worktreesOf(t), false)
		warnings := strings.Split(strings.TrimSuffix(said.String(), "\n"), "\n")
		if said.Len() == 0 {
			warnings = nil
		}
		if res.Changed == 0 && len(warnings) == 0 {
			continue
		}
		linked := 0
		if res.Changed > 0 {
			linked = res.Linked
		}
		out.Tasks = append(out.Tasks, wire.LinkedSkills{Name: t.Name, Linked: linked, Warnings: warnings})
	}
	d.reply(w, out, nil)
}

// worktreesOf is t's worktrees as resume.LinkSkills reads them: each
// repo's name, folder and creation time, and whether it is in the task's
// folder (task.Join's InTask), not a record of the old layout.
func worktreesOf(t wire.Task) []*task.Worktree {
	ws := make([]*task.Worktree, 0, len(t.Repos))
	for _, r := range t.Repos {
		ws = append(ws, &task.Worktree{RepoName: r.Repo, Path: r.Path, CreatedAt: r.Created, TaskName: t.Name, Folder: t.Folder, InTask: t.Folder != r.Path})
	}
	return ws
}
