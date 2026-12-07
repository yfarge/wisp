// command/helpers.go
package command

import (
	"fmt"
	"os"
)

func fatal(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	fmt.Fprintln(os.Stderr, "wisp: "+msg)
	if onFatal != nil {
		onFatal(msg)
	}
	os.Exit(1)
}

// onFatal, if set, also tells someone about a fatal error: a detached
// command has no terminal to print it in.
var onFatal func(msg string)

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
