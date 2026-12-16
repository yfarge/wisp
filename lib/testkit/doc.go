// Package testkit is what tests in several packages share to run wisp for
// real: the test build of wisp (Wisp), built once; the sandbox
// (NewSandbox), a fake HOME with its own state folder, a private tmux
// server and a wispd of its own; a test wispd (Daemon, DaemonIn) and the
// helpers that start it, wait for it and check its environment;
// IsolatedState, a HOME and state folder of the test's own with a wispd
// there, for a test that runs a command in its own process; Main, for
// each package's TestMain; and small helpers several packages' tests call
// (Exists, Refused, RunSelf, Command, SkipWithoutTmux).
//
// Only test files import it: deplint's "testkit is for tests" fails any
// other import, so it never reaches the binary. It imports client, wire,
// gateways and common, never a domain, so an app's tests may use it. It
// may run commands (deplint's exec list), so tests run theirs through it.
//
// A package whose tests add sandbox methods of their own declares
//
//	type sandbox struct{ *testkit.Sandbox }
//
// and a newSandbox that wraps NewSandbox: Go adds methods only to a
// package's own types.
package testkit
