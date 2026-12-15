package command

import (
	"os"
	"strings"
	"testing"
	"time"

	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/testkit"
)

// fakeAgentConfig is a config whose agent window runs a script that
// appends its first argument, then a "--" line, to <home>/argv, and waits.
func (s *sandbox) fakeAgentConfig() string {
	s.Write("bin/fakeagent", "#!/bin/sh\nprintf '%s\\n--\\n' \"$1\" >> "+s.Path("argv")+"\nsleep 600\n")
	if err := os.Chmod(s.Path("bin/fakeagent"), 0o755); err != nil {
		s.T.Fatal(err)
	}
	return "[restore]\nallow = [\"fakeagent\"]\n" +
		"[[windows]]\nname = \"agent\"\ncommand = " + `"` + s.Path("bin/fakeagent") + `"` + "\n" +
		"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"
}

// fakeAgentSandbox is a sandbox with the fake agent configured.
func fakeAgentSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t, "")
	s.Write(".config/wisp/config.toml", `tasks_dir = "`+s.Path("worktrees")+`"`+"\n"+s.fakeAgentConfig())
	s.Repo("backend")
	return s
}

const sampleBrief = "# Retire the exclusion\n\nIt's 'quoted' and has \"double\" and $HOME and `ticks`.\nSecond line.\n"

func (s *sandbox) argv() string {
	b, _ := os.ReadFile(s.Path("argv"))
	return string(b)
}

func TestABriefStartsTheAgentOnIt(t *testing.T) {
	s := fakeAgentSandbox(t)
	s.Write("brief.md", sampleBrief)

	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--brief", s.Path("brief.md"), "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.WaitFor("the agent to receive the brief", func() bool { return s.argv() != "" })
	// The shell drops the trailing newline.
	if got, want := s.argv(), strings.TrimSuffix(sampleBrief, "\n")+"\n--\n"; got != want {
		t.Errorf("agent argv = %q, want %q", got, want)
	}
	if b, err := os.ReadFile(s.Path("worktrees/feat/BRIEF.md")); err != nil || string(b) != sampleBrief {
		t.Errorf("BRIEF.md = %q, %v", b, err)
	}
}

func TestABriefsFirstLineBecomesTheOutcome(t *testing.T) {
	s := fakeAgentSandbox(t)
	s.Write("brief.md", "\n\n## Retire the exclusion\nbody\n")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--brief", s.Path("brief.md"), "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if got := s.aboutOf("feat"); got != "Retire the exclusion" {
		t.Errorf("about = %q", got)
	}
	if got := s.events(eventlog.AboutSet, "feat", ""); len(got) != 1 {
		t.Errorf("about_set events = %+v, want one", got)
	}

	// --about wins.
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat2", "--brief", s.Path("brief.md"), "--about", "Mine", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if got := s.aboutOf("feat2"); got != "Mine" {
		t.Errorf("about = %q, want --about to win", got)
	}
}

func TestBriefOnAnExistingTaskIsRefused(t *testing.T) {
	s := fakeAgentSandbox(t)
	s.Write("brief.md", sampleBrief)
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--brief", s.Path("brief.md"), "--no-attach")
	if err == nil || !strings.Contains(out, "--brief is only for a new task") {
		t.Errorf("got %v, %q; want the refusal", err, out)
	}
	if testkit.Exists(s.Path("worktrees/feat/BRIEF.md")) {
		t.Error("BRIEF.md was copied anyway")
	}
	// An empty brief file is a brief all the same.
	s.Write("empty.md", "")
	out, err = s.Wisp(s.Path("src/backend"), "add", "feat", "--brief", s.Path("empty.md"), "--no-attach")
	if err == nil || !strings.Contains(out, "--brief is only for a new task") {
		t.Errorf("with an empty brief: got %v, %q; want the refusal", err, out)
	}
}

func TestAMissingBriefFailsBeforeAnythingIsMade(t *testing.T) {
	s := fakeAgentSandbox(t)
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--brief", s.Path("nope.md"), "--no-attach"); err == nil {
		t.Fatalf("add succeeded: %s", out)
	}
	if testkit.Exists(s.Path("worktrees/feat")) || s.HasSession("feat") {
		t.Error("a task was made")
	}
}

func TestAResumeDoesNotSendTheBriefAgain(t *testing.T) {
	s := fakeAgentSandbox(t)
	s.Write("brief.md", sampleBrief)
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--brief", s.Path("brief.md"), "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.WaitFor("the brief", func() bool { return s.argv() != "" })
	if out, err := s.Wisp(s.Home, "archive", "feat"); err != nil {
		t.Fatalf("archive: %v\n%s", err, out)
	}
	if out, err := s.Wisp(s.Home, "resume", "feat", "--no-attach"); err != nil {
		t.Fatalf("resume: %v\n%s", err, out)
	}
	s.WaitFor("the session to come back", func() bool { return s.HasSession("feat") })
	time.Sleep(1500 * time.Millisecond) // time enough for an agent that would start again
	if got := s.argv(); strings.Count(got, "Retire the exclusion") != 1 {
		t.Errorf("the resume sent the brief again: %q", got)
	}
}

func TestABriefWithNoAgentWindowStillCopiesIt(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	s.Write("brief.md", sampleBrief)
	out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--brief", s.Path("brief.md"), "--no-attach")
	if err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if !strings.Contains(out, "no agent window") {
		t.Errorf("output %q doesn't say there was no agent window", out)
	}
	if !testkit.Exists(s.Path("worktrees/feat/BRIEF.md")) || s.aboutOf("feat") != "Retire the exclusion" {
		t.Error("BRIEF.md or the outcome is missing")
	}
}

// A brief is typed into a shell that may not be reading yet: a tab in it
// would be taken by completion, and a line over the terminal's 1 KB limit
// would never run. The agent gets it whole all the same.
func TestABriefWithATabAndALongLineArrivesWhole(t *testing.T) {
	s := fakeAgentSandbox(t)
	brief := "# Tabs\tand a long line\n\n" + strings.Repeat("word\tand more ", 200) + "end"
	if len(strings.Split(brief, "\n")[2]) < 2048 {
		t.Fatal("the long line is too short")
	}
	s.Write("brief.md", brief)

	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--brief", s.Path("brief.md"), "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.WaitFor("the agent to receive the brief", func() bool { return s.argv() != "" })
	if got, want := s.argv(), brief+"\n--\n"; got != want {
		t.Errorf("agent argv (%d bytes) = %.200q…, want the brief (%d bytes)", len(got), got, len(want))
	}
}
