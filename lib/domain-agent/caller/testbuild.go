//go:build !wisptest

package caller

// testBuild is whether this is a test build of wisp (-tags wisptest).
// This build isn't.
const testBuild = false
