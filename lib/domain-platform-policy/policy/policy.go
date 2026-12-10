// Package policy is the policy file: which actor may do which action on
// which resource, as data.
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

// Rule refuses an action to the actor kinds in Deny. What names the action
// and Reason says why it's refused: "agents can't <What>: <Reason>; ask the
// user".
type Rule struct {
	Deny   []string `yaml:"deny"`
	What   string   `yaml:"what"`
	Reason string   `yaml:"reason"`
}

// Policy maps "resource/action" to its rule.
type Policy map[string]Rule

// Load parses the embedded policy file.
func Load() (Policy, error) { return parse(file) }

func parse(b []byte) (Policy, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var p Policy
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("policy file: %w", err)
	}
	for key, r := range p {
		if len(r.Deny) == 0 || r.What == "" || r.Reason == "" {
			return nil, fmt.Errorf("policy file: %s needs deny, what and reason", key)
		}
		for _, kind := range r.Deny {
			if kind != actor.User && kind != actor.Agent {
				return nil, fmt.Errorf("policy file: %s: deny %q is not %q or %q", key, kind, actor.User, actor.Agent)
			}
		}
	}
	return p, nil
}
