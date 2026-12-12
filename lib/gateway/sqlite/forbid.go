//go:build !wisptest

package sqlite

// forbidden is what a test build checks before it opens the store. This
// build checks nothing.
func forbidden() error { return nil }
