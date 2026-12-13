// Package config reads the agent domain's part of config.toml.
package config

import (
	"path/filepath"
	"slices"
	"strings"

	pconfig "wisp/lib/domain-platform-config/config"
)

// Restore says which resume commands run when a session is rebuilt.
type Restore struct {
	// Allow lists the programs whose recorded resume commands run; any
	// other command is typed at the prompt without running.
	Allow []string `toml:"allow"`
}

// Section is the agent domain's keys: [restore].
type Section struct {
	Restore Restore
}

// Decode reads the section from f.
func Decode(f *pconfig.File, home string) (Section, error) {
	s := Section{Restore: Restore{Allow: []string{"claude", "omp"}}}
	if _, err := f.Decode("restore", &s.Restore); err != nil {
		return Section{}, err
	}
	return s, nil
}

// IsAgent reports whether a window's command starts an agent: its first
// word is a program [restore] allows, by its base name.
func (s Section) IsAgent(command string) bool {
	f := strings.Fields(command)
	if len(f) == 0 {
		return false
	}
	return slices.Contains(s.Restore.Allow, filepath.Base(f[0]))
}
