package wire

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
)

func TestAcceptsAClientInsideTheDaemonsRange(t *testing.T) {
	for _, tc := range []struct {
		client int
		want   bool
	}{{0, false}, {1, true}, {2, true}, {3, false}} {
		if got := Accepts(1, 2, tc.client); got != tc.want {
			t.Errorf("Accepts(1, 2, %d) = %v, want %v", tc.client, got, tc.want)
		}
	}
}

func TestErrorReadsAsCodeAndMessage(t *testing.T) {
	var err error = &Error{Code: CodeNotOwner, Message: "uid 501 is not the owner"}
	if got, want := err.Error(), "not_owner: uid 501 is not the owner"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestHealthAndVersionKeepTheirJSONNames(t *testing.T) {
	h, err := json.Marshal(Health{OK: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(h), `{"ok":true}`; got != want {
		t.Errorf("Health = %s, want %s", got, want)
	}
	v, err := json.Marshal(Version{
		Build: "abc", API: 1, MinAPI: 1, PID: 42,
		Started: time.Date(2026, 12, 11, 1, 2, 3, 0, time.UTC), Exe: "/bin/wisp",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"build":"abc","api":1,"min_api":1,"pid":42,"started":"2026-12-11T01:02:03Z","exe":"/bin/wisp"}`
	if string(v) != want {
		t.Errorf("Version = %s, want %s", v, want)
	}
}

func TestWireCodesAreErrsCodes(t *testing.T) {
	if CodeNotFound != "not_found" || CodeInternal != "internal" {
		t.Errorf("CodeNotFound = %q, CodeInternal = %q; want not_found, internal", CodeNotFound, CodeInternal)
	}
	if CodeNotFound != string(errs.NotFound) || CodeInternal != string(errs.Internal) {
		t.Error("wire's codes differ from errs'")
	}
}

// A token in WISP_AGENT is one of the variables wisp keeps out of what it
// starts for you (tmux's windows, the picker, a resumed run): wire's name
// for it is actor's.
func TestTheTokenVariableIsAnAgentVariable(t *testing.T) {
	if EnvAgent != actor.EnvToken {
		t.Errorf("wire.EnvAgent = %s, actor.EnvToken = %s; want the same", EnvAgent, actor.EnvToken)
	}
	if !slices.Contains(actor.AgentVars(), EnvAgent) {
		t.Errorf("actor.AgentVars() = %v, want it to hold %s", actor.AgentVars(), EnvAgent)
	}
}
