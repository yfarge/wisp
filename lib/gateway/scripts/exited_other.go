//go:build !darwin && !linux

package scripts

import "errors"

// waitExited can't wait for a child's exit without reaping it here, so
// waitGroup guards its signal with a flag instead.
func waitExited(int) error { return errors.ErrUnsupported }
