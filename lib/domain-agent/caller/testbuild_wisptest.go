//go:build wisptest

package caller

// testBuild is whether this is a test build of wisp (-tags wisptest).
// This build is: its walk stops at the go test binary that runs it.
const testBuild = true
