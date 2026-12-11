// Package cli will be the wisp command line client: it parses commands and calls wispd over the socket.
// Until stage 7 it holds only the exit-code table and the error text:
//   - the table maps each errs code to an exit code (every one is 1, and none may be 2, which Claude Code reads as "block");
//   - Message is the text for stderr, and Finish writes it and returns the exit code.
//
// `main.go` calls `Finish` at most once per run, and is the only place that exits.
package cli
