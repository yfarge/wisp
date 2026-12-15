package client

import (
	"errors"
	"fmt"
	"strings"

	"wisp/lib/common/errs"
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
// changes, and launchd starts it again after its 1 s throttle.
func SkewAdvice(program, self string) string {
	switch program {
	case "":
		return "when launchd runs this wisp, wispd restarts on this wisp's build by itself within about 11 s; otherwise wisp daemon install points launchd at this wisp"
	case self:
		return "launchd runs this wisp, so wispd restarts on this wisp's build by itself within about 11 s"
	default:
		return fmt.Sprintf("launchd runs %s, not this wisp (%s); wisp daemon install would point launchd at this wisp", program, self)
	}
}

// FromWire turns a reply's *wire.Error back into the typed error it came
// from. Codes wisp knows keep their code and text. Others, not_owner and
// api_mismatch included, become internal, said to come from wispd.
func FromWire(err error) error {
	var we *wire.Error
	if !errors.As(err, &we) {
		return err
	}
	// A usage line prints as it is, as the command's own would.
	if we.Code == string(errs.Usage) && strings.HasPrefix(we.Message, "usage: ") {
		return errs.UsageText(we.Message)
	}
	for _, c := range errs.Codes() {
		if string(c) == we.Code {
			return errs.New(c, "%s", we.Message)
		}
	}
	return errs.New(errs.Internal, "wispd: %s", we.Message)
}

// Refused reports whether err is wispd's answer refusing the request, not
// a miss: no wispd, no answer in time, or wispd's own failure.
func Refused(err error) bool {
	var we *wire.Error
	return errors.As(err, &we) && we.Code != string(errs.Internal)
}

// Missed reports whether err is wispd not answering: down, slow, or of
// another build's API.
func Missed(err error) bool {
	var skew *SkewError
	return errors.Is(err, ErrUnavailable) || errors.As(err, &skew)
}
