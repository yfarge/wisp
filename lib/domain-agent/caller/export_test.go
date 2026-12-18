package caller

import (
	"testing"

	"wisp/lib/common/proc"
)

// WithoutTestBound turns the test rule (boundedByTests) off until t ends,
// as the shipped build has none.
func WithoutTestBound(t *testing.T) { setTestBound(t, nil) }

// WithTestBuildBound makes the test rule a test build's until t ends: the
// walk stops at a go test binary by its name.
func WithTestBuildBound(t *testing.T) { setTestBound(t, testBinary) }

func setTestBound(t *testing.T, bound func(proc.Proc) bool) {
	old := boundedByTests
	boundedByTests = bound
	t.Cleanup(func() { boundedByTests = old })
}
