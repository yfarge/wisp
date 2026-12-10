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
	for k, r := range p {
		if r.What == "" || len(r.Deny) == 0 {
			t.Errorf("%s: incomplete rule %+v", k, r)
		}
	}
}

func TestParseIsStrict(t *testing.T) {
	if _, err := parse([]byte("task/archive:\n  deny: [agent]\n  what: x\n  typo: 1\n")); err == nil {
		t.Error("an unknown field parsed")
	}
}
