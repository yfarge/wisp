//go:build wisptest

package main

import (
	"os"
	"strings"
)

// noteArgs appends args, a line, to the file WISP_TEST_ARGV_LOG names, in
// a test build of wisp run with it set, so a test can show which wisp
// processes a command started. A file it can't write records nothing.
func noteArgs(args []string) {
	p := os.Getenv("WISP_TEST_ARGV_LOG")
	if p == "" {
		return
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(strings.Join(args, " ") + "\n")
}
