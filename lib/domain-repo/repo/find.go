package repo

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// Find finds a repo's main checkout from its short name: the repo
// you're in, a folder of that name beside it, beside the main checkout of
// each repo already in the task, or the repo of a recorded worktree.
// known maps short names to main checkouts from the records.
func Find(name, cwdRepo string, memberRepos []string, known map[string]string, isRepo func(string) bool) (string, error) {
	if cwdRepo != "" && filepath.Base(cwdRepo) == name {
		return cwdRepo, nil
	}
	var dirs []string
	for _, repo := range append([]string{cwdRepo}, memberRepos...) {
		if repo == "" {
			continue
		}
		dir := filepath.Dir(repo)
		if p := filepath.Join(dir, name); isRepo(p) {
			return p, nil
		}
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	if p, ok := known[name]; ok && isRepo(p) {
		return p, nil
	}
	if len(dirs) == 0 {
		return "", fmt.Errorf("can't find the %s repo: run wisp add from it or from a repo beside it", name)
	}
	return "", fmt.Errorf("can't find the %s repo: looked beside %s", name, strings.Join(dirs, ", "))
}
