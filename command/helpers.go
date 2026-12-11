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

// orExit is v, or, when err isn't nil, prints it and exits as fatal does.
// It and exitOn stand in for returning the error until each command
// returns its errors.
func orExit[T any](v T, err error) T {
	exitOn(err)
	return v
}

// exitOn prints err and exits as fatal does, when err isn't nil.
func exitOn(err error) {
	if err != nil {
		fatal("%v", err)
	}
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
