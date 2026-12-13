//go:build wisptest

package sqlite

import (
	"os"

	"wisp/lib/common/errs"
)

// forbidden fails every Open and OpenCurrent in a test build of wisp run
// with WISP_FORBID_STORE=1, so a test can show a command never opened the
// store itself.
func forbidden() error {
	if os.Getenv("WISP_FORBID_STORE") == "1" {
		return errs.New(errs.Internal, "wisp test: this process may not open the store")
	}
	return nil
}
