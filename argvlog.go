//go:build !wisptest

package main

// noteArgs is what a test build does with a wisp's arguments as it
// starts. This build does nothing.
func noteArgs([]string) {}
