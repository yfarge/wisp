package policy

import "testing"

func TestEmbeddedFileParses(t *testing.T) {
	p, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(p) == 0 {
		t.Fatal("policy file has no rules")
	}
}

func TestParseIsStrict(t *testing.T) {
	if _, err := parse([]byte("task/archive:\n  deny: [agent]\n  what: x\n  reason: y\n  typo: 1\n")); err == nil {
		t.Error("an unknown field parsed")
	}
}

func TestParseRejectsRulesThatWouldFailOpen(t *testing.T) {
	for name, body := range map[string]string{
		"unknown kind": "task/archive:\n  deny: [agents]\n  what: x\n  reason: y\n",
		"wrong case":   "task/archive:\n  deny: [Agent]\n  what: x\n  reason: y\n",
		"empty deny":   "task/archive:\n  what: x\n  reason: y\n",
		"empty what":   "task/archive:\n  deny: [agent]\n  reason: y\n",
		"empty reason": "task/archive:\n  deny: [agent]\n  what: x\n",
	} {
		if _, err := parse([]byte(body)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}
