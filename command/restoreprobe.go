//go:build !wisptest

package command

// duringRestore is what a test build does as wisp db restore restores,
// holding wispd's lock at lock. This build does nothing.
func duringRestore(string) {}
