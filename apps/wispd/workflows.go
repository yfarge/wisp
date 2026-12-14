//go:build !wisptest

package wispd

import "wisp/lib/domain-platform-workflow/run"

// testWorkflows are none in a production build.
func testWorkflows() []run.Workflow { return nil }
