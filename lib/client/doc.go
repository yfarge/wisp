// Package client is the socket client that the cli, hooks and picker use to call wispd.
//
// A call has a budget: the longest it waits, from dialing to reading the reply;
// a budget of 0 has no cap. The client never retries inside a budget. Tasks,
// Task, Runs and Run are the reads; Task and Run escape the ref or id they
// put in the path. StartAgent (POST /v1/agents, which `wisp agent` asks)
// and OwnAgent (POST /v1/agents/own, which Claude's SessionStart hook
// asks) give an agent's token. Ensure is the one call that waits
// for the daemon: given a way to have launchd start it, it asks until a daemon
// of this build answers, and restarts one of another build when launchd runs
// this wisp. What to do when the daemon stays unavailable is the caller's call.
package client
