// Package shellquote quotes words for a POSIX shell, for the command
// lines wisp hands tmux, launchd, Claude's settings and the setup window.
package shellquote

import "strings"

// Quote quotes s as one word for a POSIX shell: in single quotes, each
// single quote in s closed, escaped and opened again.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
