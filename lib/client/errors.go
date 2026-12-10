package client

import (
	"errors"
	"fmt"

	"wisp/lib/wire"
)

var (
	// ErrUnavailable is the parent of every failure to get an answer from wispd.
	ErrUnavailable = errors.New("wispd is unavailable")
	// ErrDown: no socket, nothing listening on it, or the daemon went away
	// during the call.
	ErrDown = fmt.Errorf("%w: not running", ErrUnavailable)
	// ErrTimeout: no reply within the budget.
	ErrTimeout = fmt.Errorf("%w: no reply within the budget", ErrUnavailable)
)

// SkewError means the daemon is another build, or doesn't serve this client's API.
type SkewError struct {
	ClientBuild, DaemonBuild           string
	ClientAPI, DaemonMinAPI, DaemonAPI int
}

// Error is the skew and what ends it, not knowing which wisp launchd runs.
func (e *SkewError) Error() string { return e.Summary() + "; " + SkewAdvice("", "") }

// Summary names both builds, and both APIs when the client's is out of range.
func (e *SkewError) Summary() string {
	if e.Compatible() {
		return fmt.Sprintf("wispd is build %s, this wisp is build %s", e.DaemonBuild, e.ClientBuild)
	}
	return fmt.Sprintf("wispd (build %s) serves API %d to %d, this wisp (build %s) speaks API %d",
		e.DaemonBuild, e.DaemonMinAPI, e.DaemonAPI, e.ClientBuild, e.ClientAPI)
}

// Compatible reports whether the API is in range, so calls still work.
func (e *SkewError) Compatible() bool {
	return wire.Accepts(e.DaemonMinAPI, e.DaemonAPI, e.ClientAPI)
}

// SkewAdvice says what ends a skew. program is the wisp launchd runs, "" when
// that isn't known, and self is this wisp. wispd restarts when its executable
// changes, and launchd starts it again after its 10 s throttle.
func SkewAdvice(program, self string) string {
	switch program {
	case "":
		return "when launchd runs this wisp, wispd restarts on this wisp's build by itself within about 20 s; otherwise wisp daemon install points launchd at this wisp"
	case self:
		return "launchd runs this wisp, so wispd restarts on this wisp's build by itself within about 20 s"
	default:
		return fmt.Sprintf("launchd runs %s, not this wisp (%s); wisp daemon install would point launchd at this wisp", program, self)
	}
}
