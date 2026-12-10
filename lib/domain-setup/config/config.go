// Package config reads the setup domain's part of config.toml.
package config

import pconfig "wisp/lib/domain-platform-config/config"

// Section is the setup domain's keys.
type Section struct {
	// Exec goes in front of every setup command and lifecycle hook, such
	// as "mise exec --", so each runs with its branch's tool versions.
	Exec string
}

// Decode reads the section from f.
func Decode(f *pconfig.File, home string) (Section, error) {
	var s Section
	if _, err := f.Decode("exec", &s.Exec); err != nil {
		return Section{}, err
	}
	return s, nil
}
