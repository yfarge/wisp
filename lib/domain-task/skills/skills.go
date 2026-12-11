package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Repo is one of a task's worktrees.
type Repo struct {
	Name string // the repo's name, as messages name it
	Path string // its worktree, <task>/<repo>
}

// Result is what one Reconcile did.
type Result struct {
	Linked   int      // the skill links the task folder holds afterwards
	Changed  int      // the links made, pointed elsewhere or removed
	Warnings []string // one line each, for stderr after "wisp: "
}

// Reconcile makes <folder>/.claude/skills hold a link to each skill of
// repos, given in the order they joined the task: it makes the links that
// are missing, points a wrong one at the right skill, and removes those
// whose repo or skill is gone. It never fails: what it can't do is a
// warning. A second run with nothing changed does nothing.
//
// A skill is a folder, or a link that resolves to one, in a worktree's
// .claude/skills. Its link is ../../<repo>/.claude/skills/<name>, relative
// so it survives a rename of the task, and to the entry itself, never to
// what the entry resolves to. When two repos have a skill of one name,
// the one already linked stays, else the first repo's. Only links into
// <folder>/<repo>/.claude/skills are wisp's: anything else there is left
// as it is. In the old layout the worktree is the task's folder, and
// nothing is linked.
func Reconcile(folder string, repos []Repo) Result {
	var res Result
	warn := func(format string, a ...any) { res.Warnings = append(res.Warnings, fmt.Sprintf(format, a...)) }
	folder = filepath.Clean(folder)
	for _, r := range repos {
		if filepath.Clean(r.Path) == folder {
			return res
		}
	}
	dir := filepath.Join(folder, ".claude", "skills")
	if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
		warn("warning: %s isn't a folder: no skills linked", dir)
		return res
	}

	// The links wisp made: each one's target as written, and where it points.
	type link struct{ target, points string }
	made := map[string]link{}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		warn("warning: reading %s: %v", dir, err)
		return res
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if target, points, ok := wispLink(folder, p); ok {
			made[e.Name()] = link{target, points}
		}
	}

	// Each skill name's candidates, in the repos' order.
	type candidate struct{ repo, target, points string }
	candidates := map[string][]candidate{}
	var names []string
	for _, r := range repos {
		rel, err := filepath.Rel(folder, filepath.Clean(r.Path))
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue // not in the task's folder
		}
		found, err := skillsIn(filepath.Join(r.Path, ".claude", "skills"))
		if err != nil {
			warn("warning: reading %s's skills: %v", r.Name, err)
		}
		for _, name := range found {
			if candidates[name] == nil {
				names = append(names, name)
			}
			candidates[name] = append(candidates[name], candidate{
				repo:   r.Name,
				target: filepath.Join("..", "..", rel, ".claude", "skills", name),
				points: filepath.Join(r.Path, ".claude", "skills", name),
			})
		}
	}

	wanted := map[string]bool{}
	for _, name := range names {
		cs := candidates[name]
		have, isMade := made[name]
		win := cs[0]
		for _, c := range cs {
			if isMade && filepath.Clean(c.points) == have.points {
				win = c
				break
			}
		}
		for _, c := range cs {
			if c != win {
				warn("skill %s in %s isn't linked: %s has one by that name", name, c.repo, win.repo)
			}
		}
		p := filepath.Join(dir, name)
		if !isMade {
			if _, err := os.Lstat(p); err == nil {
				warn("skill %s in %s isn't linked: %s isn't a link wisp made", name, win.repo, p)
				continue
			}
		}
		wanted[name] = true
		if isMade && have.target == win.target {
			res.Linked++
			continue
		}
		if err := linkAt(dir, name, win.target); err != nil {
			warn("warning: linking skill %s in %s: %v", name, win.repo, err)
			continue
		}
		res.Linked++
		res.Changed++
	}

	for _, name := range sortedKeys(made) {
		if wanted[name] {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			warn("warning: removing the link to skill %s: %v", name, err)
			continue
		}
		res.Changed++
	}
	return res
}

// wispLink reports whether p is a link wisp made: one whose target,
// read as written, is <folder>/<repo>/.claude/skills/<name>. It returns
// the target and where it points.
func wispLink(folder, p string) (target, points string, ok bool) {
	fi, err := os.Lstat(p)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return "", "", false
	}
	target, err = os.Readlink(p)
	if err != nil {
		return "", "", false
	}
	points = target
	if !filepath.IsAbs(points) {
		points = filepath.Join(filepath.Dir(p), points)
	}
	rel, err := filepath.Rel(folder, points)
	if err != nil {
		return "", "", false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 4 || parts[0] == ".." || parts[1] != ".claude" || parts[2] != "skills" {
		return "", "", false
	}
	return target, points, true
}

// skillsIn lists the skills in a worktree's .claude/skills: the entries
// that are folders or resolve to one. A missing folder has none.
func skillsIn(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	var out []string
	for _, e := range entries {
		if fi, err := os.Stat(filepath.Join(dir, e.Name())); err == nil && fi.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, err
}

// linkAt makes dir/name a link to target, in place of a link already
// there: made beside it and renamed over it, so the name always resolves.
func linkAt(dir, name, target string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+name+".wisp-tmp")
	_ = os.Remove(tmp) // left by a run that stopped; may not exist
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmp) // the link failed; its temporary goes
		return err
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
