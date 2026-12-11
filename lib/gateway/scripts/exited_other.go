//go:build !darwin && !linux

package scripts

import "errors"

// leaderExited can't wait for a child's exit without reaping it here, so
// waitGroup never signals the group: it only waits (guardedWait).
func leaderExited(int) error { return errors.ErrUnsupported }
