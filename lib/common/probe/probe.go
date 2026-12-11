// Package probe is what a domain's probe found. On resume the workflow
// engine asks a checked activity that started but never finished whether
// its change happened: Happened marks it done, NotHappened runs it, and
// Unknown parks the run. The probes themselves belong to the domain that
// owns the thing they check, such as worktree.CheckedOut.
package probe

import "fmt"

// Outcome is a probe's answer. The zero Outcome is Unknown, so a probe
// that can't tell needn't say so.
type Outcome int

const (
	Unknown     Outcome = iota // the probe can't tell
	Happened                   // the change is there
	NotHappened                // the change isn't there, so running it is safe
)

func (o Outcome) String() string {
	switch o {
	case Unknown:
		return "unknown"
	case Happened:
		return "happened"
	case NotHappened:
		return "not happened"
	}
	return fmt.Sprintf("Outcome(%d)", int(o))
}
