package command

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// commitSkill commits the skill folder .claude/skills/<name> to the repo
// src/<repo> and pushes it, so a new worktree has it.
func (s *sandbox) commitSkill(repo, name string) {
	s.t.Helper()
	s.write("src/"+repo+"/.claude/skills/"+name+"/SKILL.md", "---\nname: "+name+"\n---\n")
	s.commitAll(repo, "skill "+name)
}

func (s *sandbox) commitAll(repo, message string) {
	s.t.Helper()
	dir := s.path("src/" + repo)
	s.run(dir, "git", "add", "-A")
	s.run(dir, "git", "commit", "-q", "-m", message)
	s.run(dir, "git", "push", "-q")
}

// skillLinks reads a task folder's .claude/skills: each entry and its
// link target ("" for an entry that isn't a link).
func (s *sandbox) skillLinks(task string) map[string]string {
	s.t.Helper()
	dir := s.path("worktrees/" + task + "/.claude/skills")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return map[string]string{}
	}
	if err != nil {
		s.t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		target, _ := os.Readlink(filepath.Join(dir, e.Name()))
		out[e.Name()] = target
	}
	return out
}

func TestAddLinksEachReposSkillsIntoTheTaskFolder(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("a")
	s.repo("b")
	s.commitSkill("a", "psql")
	s.commitSkill("b", "storybook")
	// As backend's: the skill entry is itself a link, into .agents.
	s.write("src/b/.agents/skills/backfill-creator/SKILL.md", "---\nname: backfill-creator\n---\n")
	if err := os.Symlink("../../.agents/skills/backfill-creator", s.path("src/b/.claude/skills/backfill-creator")); err != nil {
		t.Fatal(err)
	}
	s.commitAll("b", "linked skill")

	out, err := s.wisp(s.path("src/a"), "add", "T", "--repos", "a,b", "--no-attach")
	if err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	want := map[string]string{
		"psql":             "../../a/.claude/skills/psql",
		"storybook":        "../../b/.claude/skills/storybook",
		"backfill-creator": "../../b/.claude/skills/backfill-creator",
	}
	if got := s.skillLinks("T"); !reflect.DeepEqual(got, want) {
		t.Fatalf("skill links: %v, want %v", got, want)
	}
	for name := range want {
		data, err := os.ReadFile(s.path("worktrees/T/.claude/skills/" + name + "/SKILL.md"))
		if err != nil || !strings.Contains(string(data), "name: "+name) {
			t.Errorf("%s's SKILL.md through the link: %v %q", name, err, data)
		}
	}
}

func TestRemovingARepoFromATaskRemovesItsSkillLinks(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("a")
	s.repo("b")
	s.commitSkill("a", "psql")
	s.commitSkill("b", "storybook")
	if out, err := s.wisp(s.path("src/a"), "add", "T", "--repos", "a,b", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	mine := s.path("worktrees/T/.claude/skills/notes")
	if err := os.MkdirAll(mine, 0o755); err != nil {
		t.Fatal(err)
	}

	if out, err := s.wisp(s.home, "remove", "T/a"); err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, out)
	}

	want := map[string]string{"storybook": "../../b/.claude/skills/storybook", "notes": ""}
	if got := s.skillLinks("T"); !reflect.DeepEqual(got, want) {
		t.Errorf("skill links: %v, want %v", got, want)
	}
}

// A task made before wisp linked skills gets its links from the next
// install-hooks, which says so once.
func TestInstallHooksLinksTheSkillsOfAnExistingTask(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("a")
	if out, err := s.wisp(s.path("src/a"), "add", "T", "--repos", "a", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.write("worktrees/T/a/.claude/skills/psql/SKILL.md", "---\nname: psql\n---\n")
	env := []string{"CLAUDE_CONFIG_DIR=" + s.path("claude")}

	out, err := s.wispWith(env, s.home, "install-hooks")
	if err != nil || !slices.Contains(strings.Split(out, "\n"), "wisp: linked 1 skill in T") {
		t.Fatalf("install-hooks: %v\n%s", err, out)
	}
	want := map[string]string{"psql": "../../a/.claude/skills/psql"}
	if got := s.skillLinks("T"); !reflect.DeepEqual(got, want) {
		t.Errorf("skill links: %v, want %v", got, want)
	}
	if out, err := s.wispWith(env, s.home, "install-hooks"); err != nil || strings.Contains(out, "linked") {
		t.Errorf("a second install-hooks, with nothing to link: %v\n%s", err, out)
	}
}

// wisp resume links the skills a repo gained since the task was made.
func TestResumeLinksASkillTheRepoGained(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("a")
	if out, err := s.wisp(s.path("src/a"), "add", "T", "--repos", "a", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.write("worktrees/T/a/.claude/skills/psql/SKILL.md", "---\nname: psql\n---\n")

	if out, err := s.wisp(s.home, "resume", "T", "--no-attach"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}

	want := map[string]string{"psql": "../../a/.claude/skills/psql"}
	if got := s.skillLinks("T"); !reflect.DeepEqual(got, want) {
		t.Errorf("skill links: %v, want %v", got, want)
	}
}

// A worktree migrate moves into a task has its skills linked there.
func TestMigrateLinksTheSkillsOfAWorktreeItMoves(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	s.oldLone("backend", "feat")
	s.write("old/backend/feat/.claude/skills/psql/SKILL.md", "---\nname: psql\n---\n")

	s.migrate("--yes")

	want := map[string]string{"psql": "../../backend/.claude/skills/psql"}
	if got := s.skillLinks("feat"); !reflect.DeepEqual(got, want) {
		t.Errorf("skill links: %v, want %v", got, want)
	}
}

// Two repos with a skill of one name: add says which isn't linked, since
// the task's repos just changed; a resume or install-hooks that changes no
// link says nothing.
func TestASkillClashIsSaidOnlyWhenTheTaskChanges(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	s.repo("mobile")
	s.commitSkill("backend", "psql")
	s.commitSkill("mobile", "psql")
	clash := "wisp: skill psql in mobile isn't linked: backend has one by that name\n"

	_, stderr, code := s.wispSplit("add", s.path("src/backend"), nil, "", "add", "T", "--repos", "backend,mobile", "--no-attach")
	if code != 0 || !strings.Contains(stderr, clash) {
		t.Fatalf("wisp add: exit %d, stderr:\n%s\nwant %q", code, stderr, clash)
	}

	stdout, stderr, code := s.wispSplit("resume", s.home, nil, "", "resume", "T", "--no-attach")
	if code != 0 || stderr != "" {
		t.Errorf("wisp resume: exit %d, stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	env := []string{"CLAUDE_CONFIG_DIR=" + s.path("claude")}
	stdout, stderr, code = s.wispSplit("install-hooks", s.home, env, "", "install-hooks")
	if code != 0 || stderr != "" || strings.Contains(stdout, "linked") {
		t.Errorf("wisp install-hooks: exit %d, stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	want := map[string]string{"psql": "../../backend/.claude/skills/psql"}
	if got := s.skillLinks("T"); !reflect.DeepEqual(got, want) {
		t.Errorf("skill links: %v, want %v", got, want)
	}
}

// install-hooks loads wispd's launch agent before it touches the store, which
// needs wispd: the fake launchctl saw bootstrap, and the sandbox's wispd is
// what answers.
func TestInstallHooksLoadsTheLaunchAgentFirst(t *testing.T) {
	s := newSandbox(t, "")
	env := []string{"CLAUDE_CONFIG_DIR=" + s.path("claude")}

	out, err := s.wispWith(env, s.home, "install-hooks")
	if err != nil {
		t.Fatalf("install-hooks: %v\n%s", err, out)
	}
	if !strings.Contains(out, "wisp: wispd is running build ") {
		t.Errorf("install-hooks doesn't say wispd is running:\n%s", out)
	}
	if _, err := os.Stat(s.path("Library/LaunchAgents/dev.wisp.daemon.plist")); err != nil {
		t.Errorf("the plist isn't written: %v", err)
	}
	var bootstrapped bool
	for _, c := range s.launchctl.Calls() {
		bootstrapped = bootstrapped || c[0] == "bootstrap"
	}
	if !bootstrapped {
		t.Errorf("launchctl saw %q, want a bootstrap", s.launchctl.Calls())
	}
}
