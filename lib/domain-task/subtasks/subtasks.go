package subtasks

import (
	"sort"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// Children are the tasks made directly under id, sorted by id. parents maps
// each task to its parent, as task.Parents reads it.
func Children(parents map[task.ID]task.ID, id task.ID) []task.ID {
	out := []task.ID{}
	for child, parent := range parents {
		if parent == id {
			out = append(out, child)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Descendants are the sub tasks under root, their sub tasks and so on,
// breadth first with each level's children sorted. It never includes root,
// and lists each task once, so a cycle in parents can't make it loop.
func Descendants(parents map[task.ID]task.ID, root task.ID) []task.ID {
	seen := map[task.ID]bool{root: true}
	out := []task.ID{}
	for queue := []task.ID{root}; len(queue) > 0; queue = queue[1:] {
		for _, child := range Children(parents, queue[0]) {
			if seen[child] {
				continue
			}
			seen[child] = true
			out = append(out, child)
			queue = append(queue, child)
		}
	}
	return out
}

// Scope is id, its descendants, and their worktrees. An id with no task row
// gives an empty Scope.
func Scope(q sqlite.Tx, id task.ID) (actor.Scope, error) {
	all, err := task.All(q)
	if err != nil {
		return actor.Scope{}, err
	}
	if _, ok := all[id]; !ok {
		return actor.Scope{}, nil
	}
	parents, err := task.Parents(q)
	if err != nil {
		return actor.Scope{}, err
	}
	tasks := append([]task.ID{id}, Descendants(parents, id)...)
	scope := actor.Scope{Tasks: qid.Strings(tasks), Worktrees: []string{}}
	for _, t := range tasks {
		ids, err := members.WorktreesOf(q, t)
		if err != nil {
			return actor.Scope{}, err
		}
		scope.Worktrees = append(scope.Worktrees, qid.Strings(ids)...)
	}
	sort.Strings(scope.Worktrees)
	return scope, nil
}
