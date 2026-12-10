// Package config reads the worktree domain's part of config.toml.
package config

import pconfig "wisp/lib/domain-platform-config/config"

// Section is the worktree domain's keys.
type Section struct {
	// OldRoot is the folder the old layout kept worktrees in, read from
	// worktree_dir. It has no default: empty means there is none.
	OldRoot        string
	DefaultBaseRef string
}

// Decode reads the section from f, with ~ expanded against home.
func Decode(f *pconfig.File, home string) (Section, error) {
	var s Section
	if _, err := f.Decode("worktree_dir", &s.OldRoot); err != nil {
		return Section{}, err
	}
	if _, err := f.Decode("default_base_ref", &s.DefaultBaseRef); err != nil {
		return Section{}, err
	}
	s.OldRoot = pconfig.ExpandTilde(s.OldRoot, home)
	return s, nil
}
