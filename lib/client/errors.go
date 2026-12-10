package client

import (
	"errors"
	"fmt"
)

var (
	// ErrUnavailable is the parent of every failure to get an answer from wispd.
	ErrUnavailable = errors.New("wispd is unavailable")
	// ErrDown: no socket, or nothing listening on it.
	ErrDown = fmt.Errorf("%w: not running", ErrUnavailable)
	// ErrTimeout: no reply within the budget.
	ErrTimeout = fmt.Errorf("%w: no reply within the budget", ErrUnavailable)
)

// SkewError means the daemon is another build, or doesn't serve this client's API.
type SkewError struct {
	ClientBuild, DaemonBuild           string
	ClientAPI, DaemonMinAPI, DaemonAPI int
}

func (e *SkewError) Error() string {
	if e.Compatible() {
		return fmt.Sprintf("wispd is build %s, this wisp is build %s; run `wisp daemon restart`", e.DaemonBuild, e.ClientBuild)
	}
	return fmt.Sprintf("wispd (build %s) serves API %d to %d, this wisp (build %s) speaks API %d; run `wisp daemon restart`",
		e.DaemonBuild, e.DaemonMinAPI, e.DaemonAPI, e.ClientBuild, e.ClientAPI)
}

// Compatible reports whether the API is in range, so calls still work.
func (e *SkewError) Compatible() bool {
	return e.ClientAPI >= e.DaemonMinAPI && e.ClientAPI <= e.DaemonAPI
}
