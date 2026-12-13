package claude

import (
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/common/stdio"
)

// claudeOn puts a claude program in a folder of its own and gives a run's
// context whose PATH is that folder, with the program's path.
func claudeOn(t *testing.T) (ctxPATH []string, bin string) {
	t.Helper()
	dir := t.TempDir()
	bin = filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return []string{"PATH=" + dir}, bin
}

// An agent's command starts through wisp agent, so its agent gets a
// token, when it runs Claude by a program on the run's PATH; omp, which
// has no adapter, and a line that sets a variable first, are typed as
// they are.
func TestAnAgentsLineGoesThroughWispAgent(t *testing.T) {
	env, bin := claudeOn(t)
	ctx := stdio.WithEnv(t.Context(), env)
	wisp := "'/opt/my bin/wisp'"
	for cmd, want := range map[string]string{
		"claude --permission-mode=auto":    wisp + " agent claude -- claude --permission-mode=auto",
		bin:                                wisp + " agent claude -- " + bin,
		"claude --resume abc --model opus": wisp + " agent claude -- claude --resume abc --model opus",
		"omp":                              "omp",
		"FOO=1 claude":                     "FOO=1 claude",
		"":                                 "",
	} {
		if got := StartCommand(ctx, cmd, "/opt/my bin/wisp"); got != want {
			t.Errorf("StartCommand(%q) = %q, want %q", cmd, got, want)
		}
	}
}

// wisp agent can run only a program: a line the shell must run itself (a
// builtin or keyword first, or a claude that is an alias or a function,
// found on no PATH) is typed as it is, and its agent starts without a
// token, as before. The PATH searched is the run's, not wispd's.
func TestALineOnlyTheShellCanRunIsTypedAsItIs(t *testing.T) {
	env, _ := claudeOn(t)
	ctx := stdio.WithEnv(t.Context(), env)
	for _, line := range []string{"exec claude", "command claude --model opus", "builtin claude", "time claude", "noglob claude"} {
		if got := StartCommand(ctx, line, "/bin/wisp"); got != line {
			t.Errorf("StartCommand(%q) = %q, want it typed as it is", line, got)
		}
	}
	// claude is on this process's PATH, but not on the run's: there it is
	// an alias or a function.
	_, bin := claudeOn(t)
	t.Setenv("PATH", filepath.Dir(bin))
	noClaude := stdio.WithEnv(t.Context(), []string{"PATH=" + t.TempDir()})
	if got := StartCommand(noClaude, "claude --model opus", "/bin/wisp"); got != "claude --model opus" {
		t.Errorf("StartCommand of a claude on no PATH of the run's = %q, want it typed as it is", got)
	}
}
