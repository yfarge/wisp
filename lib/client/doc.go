// Package client is the socket client that the cli, hooks and picker use to call wispd.
//
// A call has a budget: the longest it waits, from dialing to reading the reply.
// The client never retries inside a budget, never starts the daemon, and never
// decides what to do when the daemon is unavailable: its caller does.
package client
