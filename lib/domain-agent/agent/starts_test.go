package agent

import (
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/common/stdio"
	"wisp/lib/domain-session/snapshot"
)

// Starts types each agent's line, Claude's through wisp agent when the
// run finds claude on its PATH, and counts the ones that start fresh.
func TestStartsTypesEachAgentsLine(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := stdio.WithEnv(t.Context(), []string{"PATH=" + dir})
	starts := []ToStart{
		{TmuxPane: "%1", Plan: snapshot.Plan{Kind: snapshot.Fresh, Command: "claude --model opus"}, Reason: "transcript gone"},
		{TmuxPane: "%2", Plan: snapshot.Plan{Kind: snapshot.Fresh, Command: bin + " --permission-mode=auto"}},
		{TmuxPane: "%3", Plan: snapshot.Plan{Kind: snapshot.Fresh, Command: "agentx --resume abc"}},
	}
	typed := map[string]string{}
	got := Starts(ctx, starts, "/bin/wisp", func(pane, line string) error { typed[pane] = line; return nil })
	for pane, want := range map[string]string{
		"%1": "'/bin/wisp' agent claude -- claude --model opus",
		"%2": "'/bin/wisp' agent claude -- " + bin + " --permission-mode=auto",
		"%3": "agentx --resume abc",
	} {
		if typed[pane] != want {
			t.Errorf("typed in %s: %q, want %q", pane, typed[pane], want)
		}
	}
	if got.Resumed != 0 || len(got.Fresh) != 3 || got.Fresh[0] != "transcript gone" || len(got.Problems) != 0 {
		t.Errorf("Starts = %+v, want 3 started fresh, the first for its transcript", got)
	}
}
