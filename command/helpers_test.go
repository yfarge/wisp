package command

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/sqlite"
)

// The helpers return their errors; none exits the process, so this test
// binary lives to check them.

func TestOpenStoreReturnsItsError(t *testing.T) {
	isolatedState(t)
	file := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", file) // a file, where the state folder goes
	st, err := openStore()
	if err == nil {
		if st != nil {
			st.Close()
		}
		t.Fatal("openStore() with a file for its state folder: no error, want one")
	}
}

func TestLoadConfigSaysWhatFailed(t *testing.T) {
	isolatedState(t, "this isn't toml")
	_, err := loadConfig()
	if err == nil {
		t.Fatal("loadConfig() of a config that isn't TOML: no error, want one")
	}
	if !strings.HasPrefix(err.Error(), "failed to load config: ") {
		t.Errorf("error %q, want it to start failed to load config: ", err)
	}
	if errors.Unwrap(err) == nil {
		t.Errorf("error %q doesn't wrap the config's own error", err)
	}
}

func TestRefuseAgentReturnsTheRefusal(t *testing.T) {
	err := refuseAgent(actor.Actor{Kind: actor.Agent}, "task", "archive", policycheck.Facts{Task: "P"})
	var refusal *policycheck.Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("an agent with an empty scope: error %v (%T), want a *policycheck.Refusal", err, err)
	}
	codeErr(t, err, errs.RefusedForAgent, "agents can't archive a task: it stops every agent in the task; ask the user")
	if err := refuseAgent(actor.Actor{Kind: actor.User}, "task", "archive", policycheck.Facts{Task: "P"}); err != nil {
		t.Errorf("the user: %v, want nil", err)
	}
}

func TestIsRepoNameReturnsItsError(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if _, err := isRepoName(st, "backend"); err == nil || !strings.Contains(err.Error(), "sql: database is closed") {
		t.Errorf("isRepoName on a closed store: %v, want sql: database is closed", err)
	}
}
