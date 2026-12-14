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
	got := Starts(ctx, starts, "/bin/wisp", func(pane, line string) error { typed[pane] = line; return nil }, nil)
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

// Starts has watch watch each agent it resumed, and only those.
func TestStartsWatchesEachAgentItResumed(t *testing.T) {
	starts := []ToStart{
		{TmuxPane: "%1", PaneID: "p1", Plan: snapshot.Plan{Kind: snapshot.Resume, Command: "agentx --resume abc"}, Fresh: "agentx"},
		{TmuxPane: "%2", PaneID: "p2", Plan: snapshot.Plan{Kind: snapshot.Fresh, Command: "agentx"}},
	}
	var watched []string
	got := Starts(t.Context(), starts, "/bin/wisp", func(string, string) error { return nil },
		func(s ToStart) { watched = append(watched, s.PaneID) })
	if len(watched) != 1 || watched[0] != "p1" || got.Resumed != 1 {
		t.Errorf("watched %q (resumed %d), want only p1's agent", watched, got.Resumed)
	}
	// No watch watches none.
	Starts(t.Context(), starts, "/bin/wisp", func(string, string) error { return nil }, nil)
}

// A resume that failed is marked failed, so a crash never loops, and its
// pane starts fresh; one recorded again since, which worked, is left.
func TestAFailedResumeIsMarkedAndStartsFresh(t *testing.T) {
	f := newFixture(t)
	paneID1 := paneOf(t, "p1")
	f.register(t, paneID1, "%1", "@1")
	f.start(t, paneID1, SourceStartup, "")
	if err := SetResume(f.st, paneID1, Resume{Command: []string{"agentx", "--resume", "abc"}}); err != nil {
		t.Fatal(err)
	}
	s := ToStart{TmuxPane: "%1", PaneID: string(paneID1), Fresh: "agentx"}
	typed := map[string]string{}
	send := func(pane, line string) error { typed[pane] = line; return nil }

	if err := ResumeFailed(t.Context(), f.st, "/bin/wisp", send, s); err != nil || len(typed) != 0 {
		t.Fatalf("ResumeFailed of a resume never tried = %v, typed %q; want it left", err, typed)
	}
	if err := MarkRestore(f.st, paneID1, RestoreTried); err != nil {
		t.Fatal(err)
	}
	if err := ResumeFailed(t.Context(), f.st, "/bin/wisp", send, s); err != nil {
		t.Fatal(err)
	}
	if r, err := GetResume(f.st, paneID1); err != nil || r.RestoreState != RestoreFailed {
		t.Errorf("restore state = %q, %v; want %q", r.RestoreState, err, RestoreFailed)
	}
	if typed["%1"] != "agentx" {
		t.Errorf("typed in %%1: %q, want the fresh command", typed["%1"])
	}
}
