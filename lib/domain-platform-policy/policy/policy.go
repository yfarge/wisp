// Package policy is the policy file: which role may do which action on
// which resource, as data. It is deny-only and Cerbos-shaped: an entry lists
// deny rules, and an action no rule matches is allowed.
package policy

import (
	"bytes"
	_ "embed"
	"fmt"

	"gopkg.in/yaml.v3"
	"wisp/lib/common/actor"
)

//go:embed policy.yaml
var file []byte

// Entry is one resource/action. What names the action in words.
type Entry struct {
	What string `yaml:"what"`
	Deny []Rule `yaml:"deny"`
}

// Rule refuses the action to the roles it lists when its condition holds.
// Reason says why: "agents can't <What>: <Reason>; ask the user".
type Rule struct {
	Roles  []string `yaml:"roles"` // user and/or agent
	When   string   `yaml:"when"`  // a condition's name; "" refuses always
	Reason string   `yaml:"reason"`
}

// Policy maps "resource/action" to its entry.
type Policy map[string]Entry

// Load parses the embedded policy file.
func Load() (Policy, error) { return Parse(file) }

// Parse reads a policy file's text and checks every entry.
func Parse(b []byte) (Policy, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var p Policy
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("policy file: %w", err)
	}
	for key, e := range p {
		if e.What == "" {
			return nil, fmt.Errorf("policy file: %s: needs what", key)
		}
		if len(e.Deny) == 0 {
			return nil, fmt.Errorf("policy file: %s: needs deny", key)
		}
		for i, r := range e.Deny {
			if len(r.Roles) == 0 {
				return nil, fmt.Errorf("policy file: %s: deny %d needs roles", key, i+1)
			}
			if r.Reason == "" {
				return nil, fmt.Errorf("policy file: %s: deny %d needs reason", key, i+1)
			}
			for _, role := range r.Roles {
				if role != actor.User && role != actor.Agent {
					return nil, fmt.Errorf("policy file: %s: deny %d: role %q is not %q or %q", key, i+1, role, actor.User, actor.Agent)
				}
			}
		}
	}
	return p, nil
}
