// Package e2e holds wisp's black-box tests: test files only, each driving
// the built wisp, tmux and git through a sandbox (lib/testkit), and
// reading or seeding the database through the domains where a test needs
// to. It calls no app's code: a test that calls a package's functions
// lives beside that package. Nothing imports it.
//
// Each test file's own sandbox methods are on this package's sandbox,
// which wraps testkit's (sandbox_test.go).
package e2e
