// command/helpers.go
package command

import (
	"fmt"
	"os"
)

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "wisp: "+format+"\n", args...)
	os.Exit(1)
}

// takeFlag removes a boolean flag from args and reports whether it was there.
func takeFlag(args []string, flag string) ([]string, bool) {
	var rest []string
	found := false
	for _, a := range args {
		if a == flag {
			found = true
		} else {
			rest = append(rest, a)
		}
	}
	return rest, found
}
