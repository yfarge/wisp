// Package config reads the repo domain's part of config.toml: the global
// setup and teardown commands and hooks, and each repo's own.
package config

import (
	"fmt"
	"io"
	"slices"
	"sort"

	pconfig "wisp/lib/domain-platform-config/config"
)

type RepoConfig struct {
	Setup    []string            `toml:"setup"`
	Teardown []string            `toml:"teardown"`
	Hooks    map[string][]string `toml:"hooks"`
}

// Section is the repo domain's keys: setup, teardown, [hooks] and [repos].
type Section struct {
	// Setup runs in a window of its own, after the global commands.
	Setup []string
	// Teardown runs before a worktree is removed, after the global
	// commands. A failure stops the remove.
	Teardown []string
	// Hooks holds after-worktree-rename, and the old remove hooks'
	// commands under before-worktree-remove, which TeardownFor runs.
	Hooks map[string][]string
	Repos map[string]RepoConfig

	// notes are the hook warnings Decode found; Warn prints them.
	notes []func(path string) string
}

// renameHook is the one hook wisp still runs.
const renameHook = "after-worktree-rename"

// teardownKey is the name of the teardown key, which belongs beside setup,
// not in a hooks table.
const teardownKey = "teardown"

// oldRemoveHooks are the hooks that ran where teardown runs now. Their
// commands run as teardown, after it, under the first name.
var oldRemoveHooks = []string{"before-worktree-remove", "before-workspace-remove"}

// oldHookNames are hook names from before worktrees were called that, and
// the hooks that run at the same moment now.
var oldHookNames = map[string]string{
	"after-workspace-rename": renameHook,
}

// Decode reads the section from f. The old remove hooks run as teardown,
// and after-workspace-rename as after-worktree-rename. Every other hook no
// longer runs. Warn reports each of these, so a hook never stops running
// silently.
func Decode(f *pconfig.File, home string) (Section, error) {
	var s Section
	for _, d := range []struct {
		key string
		to  any
	}{{"setup", &s.Setup}, {"teardown", &s.Teardown}, {"hooks", &s.Hooks}, {"repos", &s.Repos}} {
		if _, err := f.Decode(d.key, d.to); err != nil {
			return Section{}, err
		}
	}

	warned := map[string]bool{}
	// repo is empty for the top-level [hooks].
	fix := func(section, repo string, hooks map[string][]string) {
		home := "at the top level"
		if repo != "" {
			home = fmt.Sprintf("in [repos.%q]", repo)
		}
		keys := make([]string, 0, len(hooks))
		for k := range hooks {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var teardown []string
		for _, k := range oldRemoveHooks {
			teardown = append(teardown, hooks[k]...)
		}
		// Renaming an old remove hook in place leaves teardown in the hooks
		// table. It runs, and the warning says where it goes.
		teardown = append(teardown, hooks[teardownKey]...)
		for _, k := range keys {
			now, renamed := oldHookNames[k]
			switch {
			case k == renameHook:
				// It runs as it is.
			case renamed:
				if _, both := hooks[now]; both {
					if !warned[k] {
						s.notes = append(s.notes, func(path string) string {
							return fmt.Sprintf("wisp: config: %s is now %s, and both are set in %s; %s is ignored\n", k, now, path, k)
						})
					}
				} else {
					hooks[now] = hooks[k]
					if !warned[k] {
						s.notes = append(s.notes, func(path string) string {
							return fmt.Sprintf("wisp: config: %s is now %s; rename it in %s\n", k, now, path)
						})
					}
				}
				warned[k] = true
				delete(hooks, k)
			case k == teardownKey:
				s.notes = append(s.notes, func(path string) string {
					return fmt.Sprintf("wisp: config: teardown goes beside setup %s, not in %s; move it there in %s\n", home, section, path)
				})
				delete(hooks, k)
			case slices.Contains(oldRemoveHooks, k):
				s.notes = append(s.notes, func(path string) string {
					return fmt.Sprintf("wisp: config: %s is now teardown; move it to teardown = [...] %s, beside setup, in %s\n", k, home, path)
				})
				delete(hooks, k)
			default:
				s.notes = append(s.notes, func(path string) string {
					return fmt.Sprintf("wisp: config: hook %s in %s of %s no longer runs; wisp runs only setup, teardown and after-worktree-rename\n", k, section, path)
				})
				delete(hooks, k)
			}
		}
		if len(teardown) > 0 {
			hooks[oldRemoveHooks[0]] = teardown
		}
	}
	fix("[hooks]", "", s.Hooks)
	repos := make([]string, 0, len(s.Repos))
	for r := range s.Repos {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	for _, r := range repos {
		fix("[repos."+r+".hooks]", r, s.Repos[r].Hooks)
	}
	return s, nil
}

// Warn writes the hook warnings for the config file at path to w, in the
// order Decode found them.
func (s Section) Warn(w io.Writer, path string) {
	for _, n := range s.notes {
		fmt.Fprint(w, n(path))
	}
}

// SetupFor returns the setup commands for a repo: the global ones, then
// the repo's own.
func (s Section) SetupFor(repo string) []string {
	cmds := append([]string{}, s.Setup...)
	if rc, ok := s.Repos[repo]; ok {
		cmds = append(cmds, rc.Setup...)
	}
	return cmds
}

// TeardownFor returns the teardown commands for a repo: the global ones,
// then the repo's own, then the old remove hooks' commands, global then
// the repo's.
func (s Section) TeardownFor(repo string) []string {
	cmds := append([]string{}, s.Teardown...)
	rc := s.Repos[repo]
	cmds = append(cmds, rc.Teardown...)
	cmds = append(cmds, s.Hooks[oldRemoveHooks[0]]...)
	return append(cmds, rc.Hooks[oldRemoveHooks[0]]...)
}

// RepoHooks returns a repo's own hooks, or nil.
func (s Section) RepoHooks(repo string) map[string][]string {
	if rc, ok := s.Repos[repo]; ok && repo != "" {
		return rc.Hooks
	}
	return nil
}
