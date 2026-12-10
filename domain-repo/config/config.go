// Package config reads the repo domain's part of config.toml: the global
// setup commands and hooks, and each repo's own.
package config

import (
	"fmt"
	"io"
	"sort"

	pconfig "wisp/domain-platform-config/config"
)

type RepoConfig struct {
	Setup []string            `toml:"setup"`
	Hooks map[string][]string `toml:"hooks"`
}

// Section is the repo domain's keys: setup, [hooks] and [repos].
type Section struct {
	// Setup runs in a window of its own, after the global commands.
	Setup []string
	Hooks map[string][]string
	Repos map[string]RepoConfig

	// notes are the hook warnings Decode found; Warn prints them.
	notes []func(path string) string
}

// hookNames are the lifecycle hooks wisp runs.
var hookNames = map[string]bool{
	"before-worktree-create": true, "after-worktree-create": true,
	"before-session-create": true, "after-session-create": true, "after-worktree-ready": true,
	"before-worktree-remove": true, "before-session-remove": true,
	"after-session-remove": true, "after-worktree-remove": true,
	"after-worktree-rename": true,
}

// oldHookNames are hook names from before worktrees were called that, and
// the hooks that run at the same moment now.
var oldHookNames = map[string]string{
	"before-workspace-create": "before-worktree-create",
	"after-workspace-create":  "after-worktree-ready",
	"before-workspace-remove": "before-worktree-remove",
	"after-workspace-remove":  "after-worktree-remove",
	"after-workspace-rename":  "after-worktree-rename",
}

// Decode reads the section from f. An old hook name works as its new one;
// where both are set, the new one wins. Warn reports each rename and each
// hook name wisp doesn't know, so a hook never stops running silently.
func Decode(f *pconfig.File, home string) (Section, error) {
	var s Section
	for _, d := range []struct {
		key string
		to  any
	}{{"setup", &s.Setup}, {"hooks", &s.Hooks}, {"repos", &s.Repos}} {
		if _, err := f.Decode(d.key, d.to); err != nil {
			return Section{}, err
		}
	}

	warned := map[string]bool{}
	fix := func(section string, hooks map[string][]string) {
		keys := make([]string, 0, len(hooks))
		for k := range hooks {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if now, old := oldHookNames[k]; old {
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
			} else if !hookNames[k] {
				s.notes = append(s.notes, func(path string) string {
					return fmt.Sprintf("wisp: config: unknown hook %s in %s of %s; it never runs\n", k, section, path)
				})
			}
		}
	}
	fix("[hooks]", s.Hooks)
	repos := make([]string, 0, len(s.Repos))
	for r := range s.Repos {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	for _, r := range repos {
		fix("[repos."+r+".hooks]", s.Repos[r].Hooks)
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

// RepoHooks returns a repo's own lifecycle hooks, or nil.
func (s Section) RepoHooks(repo string) map[string][]string {
	if rc, ok := s.Repos[repo]; ok && repo != "" {
		return rc.Hooks
	}
	return nil
}
