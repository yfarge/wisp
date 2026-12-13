package run

import (
	"reflect"
	"testing"
)

// A secret-named variable is one whose name holds TOKEN, KEY, SECRET,
// PASSWORD, PASSPHRASE, CREDENTIAL or AUTH, in any case. The match is by
// substring on purpose: SSH_AUTH_SOCK, XAUTHORITY and GIT_AUTHOR_* match
// too, and a resumed run takes them from the resuming process.
func TestSecretNames(t *testing.T) {
	for _, c := range []struct {
		name   string
		secret bool
	}{
		{"GH_TOKEN", true},
		{"anthropic_api_key", true},
		{"DB_PASSWORD", true},
		{"SSH_PASSPHRASE", true},
		{"AWS_CREDENTIALS", true},
		{"MY_Secret_X", true},
		{"GITHUB_AUTH", true},
		{"SSH_AUTH_SOCK", true},
		{"XAUTHORITY", true},
		{"GIT_AUTHOR_NAME", true},
		{"GIT_AUTHOR_EMAIL", true},
		{"KEYCHAIN", true},
		{"PATH", false},
		{"HOME", false},
		{"XDG_STATE_HOME", false},
		{"WISP_TMUX_SOCKET", false},
		{"TERM", false},
		{"", false},
	} {
		if got := SecretName(c.name); got != c.secret {
			t.Errorf("SecretName(%q) = %v, want %v", c.name, got, c.secret)
		}
	}
}

// Storable leaves out secret-named variables, an agent's token
// (WISP_AGENT) and the test failpoint, so no row, backup or wisp-before
// copy holds them. nil stays nil: a run with no environment.
func TestStorableLeavesSecretsOut(t *testing.T) {
	env := []string{"PATH=/bin", "GH_TOKEN=t", "anthropic_api_key=k", "HOME=/h", "DB_PASSWORD=p",
		"SSH_PASSPHRASE=s", "AWS_CREDENTIALS=c", "MY_Secret_X=x", "WISP_FAIL_ACTIVITY=test/a=pause", "CLAUDECODE=1",
		"WISP_AGENT=wa1.qid::agent:x.secret", "AI_AGENT=claude-code", "BARE"}
	want := []string{"PATH=/bin", "HOME=/h", "CLAUDECODE=1", "AI_AGENT=claude-code", "BARE"}
	if got := Storable(env); !reflect.DeepEqual(got, want) {
		t.Errorf("Storable = %q, want %q", got, want)
	}
	if got := Storable(nil); got != nil {
		t.Errorf("Storable(nil) = %q, want nil", got)
	}
	if got := Storable([]string{"GH_TOKEN=t"}); got == nil || len(got) != 0 {
		t.Errorf("Storable(only secrets) = %#v, want an empty, stored environment", got)
	}
}

// The process that resumes a run starts with the stored environment, plus
// its own secret-named variables and failpoint, less an agent's variables
// (CLAUDECODE, AI_AGENT and WISP_AGENT, from either). A run with no stored
// environment resumes with the resuming process's own, less those.
func TestResumeEnvTakesSecretsFromTheResumingProcess(t *testing.T) {
	stored := []string{"PATH=/stored/bin", "HOME=/h", "CLAUDECODE=1", "AI_AGENT=claude-code", "WISP_AGENT=wa1.a.old"}
	own := []string{"PATH=/own/bin", "GH_TOKEN=two", "TERM=xterm", "CLAUDECODE=1", "AI_AGENT=claude-code", "WISP_AGENT=wa1.a.new", "WISP_FAIL_ACTIVITY=test/b=fail"}
	want := []string{"PATH=/stored/bin", "HOME=/h", "GH_TOKEN=two", "WISP_FAIL_ACTIVITY=test/b=fail"}
	if got := ResumeEnv(stored, own); !reflect.DeepEqual(got, want) {
		t.Errorf("ResumeEnv = %q, want %q", got, want)
	}

	// A secret the resuming process lacks stays absent.
	if got := ResumeEnv(stored, []string{"PATH=/own/bin"}); !reflect.DeepEqual(got, []string{"PATH=/stored/bin", "HOME=/h"}) {
		t.Errorf("ResumeEnv(own without secrets) = %q, want the stored environment less the agent's variables", got)
	}

	if got, want := ResumeEnv(nil, own), []string{"PATH=/own/bin", "GH_TOKEN=two", "TERM=xterm", "WISP_FAIL_ACTIVITY=test/b=fail"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ResumeEnv(nil, own) = %q, want %q", got, want)
	}
}
