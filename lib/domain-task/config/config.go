// Package config reads the task domain's part of config.toml.
package config

import (
	"fmt"
	"io"

	pconfig "wisp/lib/domain-platform-config/config"
)

// Task configures task folders.
type Task struct {
	// Settings is a hand-written Claude Code settings file applied to
	// every task, whatever repos it holds: each task folder's
	// settings.json is this plus the hook router, which brings each
	// repo's own hooks to work in that repo.
	Settings string `toml:"settings"`
	// ClaudeSettings is the old name of Settings. It decodes only so
	// WarnIgnored can warn that it's ignored.
	ClaudeSettings string `toml:"claude_settings"`
}

// Section is the task domain's keys: tasks_dir and [task].
type Section struct {
	// TasksDir is where every task's folder lives.
	TasksDir string
	Task     Task
}

// Decode reads the section from f, with ~ expanded against home.
func Decode(f *pconfig.File, home string) (Section, error) {
	s := Section{TasksDir: "~/.wisp/tasks"}
	if _, err := f.Decode("tasks_dir", &s.TasksDir); err != nil {
		return Section{}, err
	}
	if _, err := f.Decode("task", &s.Task); err != nil {
		return Section{}, err
	}
	s.TasksDir = pconfig.ExpandTilde(s.TasksDir, home)
	if s.Task.Settings != "" {
		s.Task.Settings = pconfig.ExpandTilde(s.Task.Settings, home)
	}
	return s, nil
}

// WarnIgnored tells w that claude_settings is set and does nothing.
func (s Section) WarnIgnored(w io.Writer) {
	if s.Task.ClaudeSettings != "" {
		fmt.Fprintln(w, "wisp: warning: [task] claude_settings is ignored; use [task] settings")
	}
}
