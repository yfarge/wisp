//go:build !wisptest

package process

// guardListening is what a test build checks before Listening runs lsof.
// This build checks nothing.
func guardListening(int) {}
