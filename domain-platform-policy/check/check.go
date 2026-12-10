// Package check is the checker every caller asks before a change.
package check

import (
	"fmt"
	"slices"

	"wisp/common/actor"
	"wisp/domain-platform-policy/policy"
)

var rules = mustLoad()

func mustLoad() policy.Policy {
	p, err := policy.Load()
	if err != nil {
		panic(err) // the embedded file is checked by tests
	}
	return p
}

// Check returns nil when a may do action on resource, else the refusal.
// A resource and action the policy doesn't list are allowed.
func Check(a actor.Actor, resource, action string) error {
	r, ok := rules[resource+"/"+action]
	if !ok || !slices.Contains(r.Deny, a.Kind) {
		return nil
	}
	return fmt.Errorf("%ss can't %s; ask the user", a.Kind, r.What)
}
