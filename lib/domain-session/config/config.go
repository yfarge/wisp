// Package config reads the session domain's part of config.toml.
package config

import pconfig "wisp/lib/domain-platform-config/config"

type Window struct {
	Name    string `toml:"name"`
	Command string `toml:"command"`
	// WaitForSetup holds the command until setup succeeds (dev servers,
	// test watchers).
	WaitForSetup bool `toml:"wait_for_setup"`
}

// Section is the session domain's keys.
type Section struct {
	Windows []Window
}

// DefaultWindows are the windows a session gets when config.toml sets
// none.
func DefaultWindows() []Window {
	return []Window{
		{Name: "editor", Command: "nvim ."},
		{Name: "claude", Command: "claude"},
		{Name: "terminal", Command: ""},
	}
}

// Decode reads the section from f. Configured windows replace the
// defaults whole.
func Decode(f *pconfig.File, home string) (Section, error) {
	// Decode onto no windows: the decoder fills an existing slice in
	// place, so a window without a command would get a default's.
	var windows []Window
	defined, err := f.Decode("windows", &windows)
	if err != nil {
		return Section{}, err
	}
	if !defined {
		windows = DefaultWindows()
	}
	return Section{Windows: windows}, nil
}
