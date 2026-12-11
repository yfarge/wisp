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
	Linked  int      // the skill links the task folder holds afterwards
	Changed int      // the links made, pointed elsewhere or removed
	Skipped []string // the skills not linked: a clash, or something else at the name
	Errors  []string // what failed, as warnings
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
// the one already linked stays, else the first repo's; the other is in
// Skipped, as is a skill whose name something else holds. Only the links
// wisp makes are wisp's (wispLink): anything else there is left as it is.
// Nothing is written when .claude or .claude/skills is a link. In the old
// layout the worktree is the task's folder, and nothing is linked.
func Reconcile(folder string, repos []Repo) Result {
	var res Result
	warn := func(format string, a ...any) { res.Errors = append(res.Errors, fmt.Sprintf(format, a...)) }
	skip := func(format string, a ...any) { res.Skipped = append(res.Skipped, fmt.Sprintf(format, a...)) }
	folder = filepath.Clean(folder)
	for _, r := range repos {
		if filepath.Clean(r.Path) == folder {
			return res
		}
	}
	dir := filepath.Join(folder, ".claude", "skills")
	if p := linkedFolder(dir); p != "" {
		warn("warning: %s is a link or a file, not a folder: no skills linked", p)
		return res
	}
	worktrees := worktreesIn(folder, repos)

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
		if target, points, ok := wispLink(folder, p, worktrees); ok {
			made[e.Name()] = link{target, points}
		}
	}

	// Each skill name's candidates, in the repos' order.
	type candidate struct{ repo, target, points string }
	candidates := map[string][]candidate{}
	var names []string
	for _, r := range repos {
		rel, err := filepath.Rel(folder, filepath.Clean(r.Path))
		if _, ok := worktrees[rel]; err != nil || !ok {
			continue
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
				skip("skill %s in %s isn't linked: %s has one by that name", name, c.repo, win.repo)
			}
		}
		p := filepath.Join(dir, name)
		if !isMade {
			if _, err := os.Lstat(p); err == nil {
				skip("skill %s in %s isn't linked: %s isn't a link wisp made", name, win.repo, p)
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

// Unlink removes the links to repos' skills that Reconcile made in
// <folder>/.claude/skills (wispLink), and that folder when it is left
// empty: undoing a new task's links, so its folder can go. Anything else
// there is left as it is, and so is the folder holding it. Like Reconcile
// it never fails: a link it can't remove is in Errors. Nothing is removed
// when .claude or .claude/skills is a link, or in the old layout.
func Unlink(folder string, repos []Repo) Result {
	var res Result
	folder = filepath.Clean(folder)
	for _, r := range repos {
		if filepath.Clean(r.Path) == folder {
			return res
		}
	}
	dir := filepath.Join(folder, ".claude", "skills")
	if linkedFolder(dir) != "" {
		return res
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return res
	}
	if err != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("warning: reading %s: %v", dir, err))
		return res
	}
	worktrees := worktreesIn(folder, repos)
	left := 0
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if _, _, ok := wispLink(folder, p, worktrees); !ok {
			left++
			continue
		}
		if err := os.Remove(p); err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("warning: removing the link to skill %s: %v", e.Name(), err))
			left++
			continue
		}
		res.Changed++
	}
	if left == 0 {
		if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
			res.Errors = append(res.Errors, fmt.Sprintf("warning: removing %s: %v", dir, err))
		}
	}
	return res
}

// linkedFolder is .claude or .claude/skills, given the skills folder dir,
// when it is a link or a file, not a folder, "" when neither is: wisp
// would write into the folder a link points at.
func linkedFolder(dir string) string {
	for _, p := range []string{filepath.Dir(dir), dir} {
		if fi, err := os.Lstat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// worktreesIn are the repos' worktree folders, each <folder>/<repo>, by
// that folder's name: wisp links only these.
func worktreesIn(folder string, repos []Repo) map[string]Repo {
	worktrees := map[string]Repo{}
	for _, r := range repos {
		rel, err := filepath.Rel(folder, filepath.Clean(r.Path))
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.ContainsRune(rel, filepath.Separator) {
			continue // not a folder of the task's own
		}
		worktrees[rel] = r
	}
	return worktrees
}

// wispLink reports whether p is a link wisp made: its target is written
// as wisp writes one, ../../<repo>/.claude/skills/<its own name>, and
// <repo> is one of the task's worktrees or a folder that is gone, as a
// repo's that left the task. A link you made, as one under another name
// or into another folder, isn't. It returns the target and where it points.
func wispLink(folder, p string, worktrees map[string]Repo) (target, points string, ok bool) {
	fi, err := os.Lstat(p)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return "", "", false
	}
	target, err = os.Readlink(p)
	if err != nil {
		return "", "", false
	}
	name := filepath.Base(p)
	parts := strings.Split(target, string(filepath.Separator))
	if len(parts) != 6 || parts[0] != ".." || parts[1] != ".." || parts[3] != ".claude" || parts[4] != "skills" || parts[5] != name {
		return "", "", false
	}
	repo := parts[2]
	if repo == "" || repo == "." || repo == ".." || repo == ".claude" {
		return "", "", false
	}
	if _, isWorktree := worktrees[repo]; !isWorktree {
		if _, err := os.Lstat(filepath.Join(folder, repo)); !os.IsNotExist(err) {
			return "", "", false // a folder of yours, or one wisp can't read
		}
	}
	return target, filepath.Join(folder, repo, ".claude", "skills", name), true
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
