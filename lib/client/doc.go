// Package client is the socket client that the cli, hooks and picker use to call wispd.
//
// A call has a budget: the longest it waits, from dialing to reading the reply.
// The client never retries inside a budget. Ensure is the one call that waits
// for the daemon: given a way to have launchd start it, it asks until a daemon
// of this build answers, and asks one of another build to restart. What to do
// when the daemon stays unavailable is the caller's call.
package client
