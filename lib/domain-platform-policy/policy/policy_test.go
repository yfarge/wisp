package policy

import (
	"strings"
	"testing"
)

func TestEmbeddedFileParses(t *testing.T) {
	p, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(p) == 0 {
		t.Fatal("policy file has no rules")
	}
	if got := p["task/archive"].Deny; len(got) != 1 || got[0].When != "not_sub_task" {
		t.Errorf("task/archive deny = %+v, want one rule with when not_sub_task", got)
	}
}

func TestParseIsStrict(t *testing.T) {
	if _, err := Parse([]byte("task/archive:\n  what: x\n  typo: 1\n  deny:\n    - roles: [agent]\n      reason: y\n")); err == nil {
		t.Error("an unknown field parsed")
	}
}

func TestParseRefusesABadEntry(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"no what":      {"task/archive:\n  deny:\n    - roles: [agent]\n      reason: y\n", "policy file: task/archive: needs what"},
		"no deny":      {"task/archive:\n  what: x\n", "policy file: task/archive: needs deny"},
		"no roles":     {"task/archive:\n  what: x\n  deny:\n    - reason: y\n", "policy file: task/archive: deny 1 needs roles"},
		"no reason":    {"task/archive:\n  what: x\n  deny:\n    - roles: [agent]\n", "policy file: task/archive: deny 1 needs reason"},
		"unknown role": {"task/archive:\n  what: x\n  deny:\n    - roles: [agents]\n      reason: y\n", "policy file: task/archive: deny 1: role \"agents\" is not"},
		"wrong case":   {"task/archive:\n  what: x\n  deny:\n    - roles: [Agent]\n      reason: y\n", "policy file: task/archive: deny 1: role \"Agent\" is not"},
	} {
		_, err := Parse([]byte(c.body))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want an error containing %q", name, err, c.want)
		}
	}
}
