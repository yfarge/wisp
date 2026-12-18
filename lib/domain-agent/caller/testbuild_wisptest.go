//go:build wisptest

package caller

// testBuild is whether this is a test build of wisp (-tags wisptest).
// This build is: its walk stops at a go test binary (boundedByTests).
const testBuild = true
