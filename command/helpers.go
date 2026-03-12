// command/helpers.go
package command

import (
	"fmt"
	"os"

	"ws/config"
	"ws/tmux"
)

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "ws: "+format+"\n", args...)
	os.Exit(1)
}

func toTmuxWindows(windows []config.Window) []tmux.WindowConfig {
	result := make([]tmux.WindowConfig, len(windows))
	for i, w := range windows {
		result[i] = tmux.WindowConfig{Name: w.Name, Command: w.Command}
	}
	return result
}
