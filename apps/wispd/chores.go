//go:build !wisptest

package wispd

// manualChores is DefaultOptions' ManualChores. This build's timers are
// always on: it ignores WISP_TEST_CHORES.
func manualChores() bool { return false }

// manualResume is DefaultOptions' ManualResume. This build always resumes
// the unfinished runs as it starts: it ignores WISP_TEST_RESUME.
func manualResume() bool { return false }
