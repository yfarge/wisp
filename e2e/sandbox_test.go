package e2e

import (
	"testing"

	"wisp/lib/testkit"
)

// sandbox is testkit's, with the methods this package's tests add.
type sandbox struct{ *testkit.Sandbox }

// newSandbox is testkit.NewSandbox, for this package's sandbox methods.
func newSandbox(t *testing.T, config string) *sandbox {
	t.Helper()
	return &sandbox{testkit.NewSandbox(t, config)}
}

// WithoutDaemon is testkit's, giving this package's sandbox back.
func (s *sandbox) WithoutDaemon() *sandbox {
	s.Sandbox.WithoutDaemon()
	return s
}
