// Package launchd writes, loads, unloads and reads wispd's launch agent, and
// kicks it (starts it when it isn't running) or restarts it.
//
// Every launchctl call in wisp goes through this package. It finds launchctl
// with exec.LookPath on each call, so a test's PATH decides which one runs.
// It builds on Linux, where launchctl is missing and its functions return
// ErrNoLaunchctl.
package launchd
