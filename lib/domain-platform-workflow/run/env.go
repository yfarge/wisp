package run

import (
	"slices"
	"strings"

	"wisp/lib/common/actor"
)

// secretWords are what make a variable's name secret, in any case.
var secretWords = []string{"TOKEN", "KEY", "SECRET", "PASSWORD", "PASSPHRASE", "CREDENTIAL", "AUTH"}

// failVar is the test builds' failpoint. Like a secret, it isn't stored:
// a run resumed by another process takes it from that process, so a run a
// test paused doesn't pause again when it is finished.
const failVar = "WISP_FAIL_ACTIVITY"

// SecretName reports whether a variable's name holds TOKEN, KEY, SECRET,
// PASSWORD, PASSPHRASE, CREDENTIAL or AUTH, in any case. The match is by
// substring, so SSH_AUTH_SOCK, XAUTHORITY and GIT_AUTHOR_NAME match too:
// a resumed run takes them from the resuming process, which is harmless.
func SecretName(name string) bool {
	upper := strings.ToUpper(name)
	return slices.ContainsFunc(secretWords, func(w string) bool { return strings.Contains(upper, w) })
}

// varName is the name of a NAME=value pair.
func varName(pair string) string {
	name, _, _ := strings.Cut(pair, "=")
	return name
}

// takenFromResumer reports whether a variable comes from the process that
// resumes a run rather than from the run's row.
func takenFromResumer(name string) bool { return SecretName(name) || name == failVar }

// tokenVar is wire.EnvAgent: an agent's token, a secret whose name says
// nothing of one.
const tokenVar = "WISP_AGENT"

// Storable is env without its secret-named variables, an agent's token
// and the failpoint: what a run stores, so no row, backup or wisp-before
// copy holds a secret. nil stays nil, a run with no environment.
func Storable(env []string) []string {
	if env == nil {
		return nil
	}
	out := []string{}
	for _, pair := range env {
		if name := varName(pair); !takenFromResumer(name) && name != tokenVar {
			out = append(out, pair)
		}
	}
	return out
}

// ResumeEnv is the environment a process that executes a stored run
// starts with: the stored one, plus the secret-named variables and the
// failpoint of own (the resuming process's environment), less an agent's
// variables (actor.AgentVars), from either: the run acts as its stored
// caller, never as the process that resumes it. A run with no stored
// environment resumes with own, less those.
func ResumeEnv(stored, own []string) []string {
	var out []string
	keep := func(pair string, ok bool) {
		if ok && !slices.Contains(actor.AgentVars(), varName(pair)) {
			out = append(out, pair)
		}
	}
	if stored == nil {
		for _, pair := range own {
			keep(pair, true)
		}
		return out
	}
	for _, pair := range stored {
		keep(pair, !takenFromResumer(varName(pair)))
	}
	for _, pair := range own {
		keep(pair, takenFromResumer(varName(pair)))
	}
	return out
}
