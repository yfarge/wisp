// Package config reads the agent domain's part of config.toml.
package config

import pconfig "wisp/lib/domain-platform-config/config"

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
