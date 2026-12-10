// Package check is the checker every caller asks before a change.
package check

import (
	"fmt"
	"slices"
	"strings"

	"wisp/lib/common/actor"
	"wisp/lib/domain-platform-policy/policy"
)

var rules = mustLoad()

func mustLoad() policy.Policy {
	p, err := policy.Load()
	if err != nil {
		panic(err) // the embedded file is checked by tests
	}
	return p
}

// Refusal is the error Check returns: who was refused, what, and the
// reasons. Reasons is a list because once rules have conditions, more
// than one can refuse the same action.
type Refusal struct {
	Kind     string // the actor kind refused, such as "agent"
	Resource string
	Action   string
	What     string // the action in words, such as "archive a task"
	Reasons  []string
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("%ss can't %s: %s; ask the user", r.Kind, r.What, strings.Join(r.Reasons, ", and "))
}

// Check returns nil when a may do action on resource, else a *Refusal.
// A resource and action the policy doesn't list are allowed.
func Check(a actor.Actor, resource, action string) error {
	r, ok := rules[resource+"/"+action]
	if !ok || !slices.Contains(r.Deny, a.Kind) {
		return nil
	}
	return &Refusal{Kind: a.Kind, Resource: resource, Action: action, What: r.What, Reasons: []string{r.Reason}}
}
