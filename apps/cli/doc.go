// Package cli will be the wisp command line client: it parses commands and calls wispd over the socket.
// Until stage 7 it holds only the exit-code table and the error text; `main.go` calls `Finish` once per run.
package cli
