package skills

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// taskFolder makes a task folder in a temporary folder, with a worktree
// folder for each repo, and returns it and the repos in that order.
func taskFolder(t *testing.T, names ...string) (string, []Repo) {
	t.Helper()
	folder := filepath.Join(t.TempDir(), "T")
	var repos []Repo
	for _, n := range names {
		p := filepath.Join(folder, n)
		mkdir(t, p)
		repos = append(repos, Repo{Name: n, Path: p})
	}
	return folder, repos
}

func mkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, p string) {
	t.Helper()
	mkdir(t, filepath.Dir(p))
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
}

// skill makes the skill folder <repo>/.claude/skills/<name> with a SKILL.md.
func skill(t *testing.T, repo Repo, name string) string {
	t.Helper()
	dir := filepath.Join(repo.Path, ".claude", "skills", name)
	mkdir(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// links reads <folder>/.claude/skills: each entry's name and link target
// ("" for an entry that isn't a link).
func links(t *testing.T, folder string) map[string]string {
	t.Helper()
	dir := filepath.Join(folder, ".claude", "skills")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return map[string]string{}
	}
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		target, _ := os.Readlink(filepath.Join(dir, e.Name()))
		out[e.Name()] = target
	}
	return out
}

func TestReconcileLinksARepoSkillsWithARelativeTarget(t *testing.T) {
	folder, repos := taskFolder(t, "backend")
	dir := skill(t, repos[0], "unit-test")
	skill(t, repos[0], "psql")
	// A file beside the skills isn't one.
	if err := os.WriteFile(filepath.Join(repos[0].Path, ".claude", "skills", "README.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	got := Reconcile(folder, repos)

	want := map[string]string{
		"psql":      "../../backend/.claude/skills/psql",
		"unit-test": "../../backend/.claude/skills/unit-test",
	}
	if l := links(t, folder); !reflect.DeepEqual(l, want) {
		t.Fatalf("links: %v, want %v", l, want)
	}
	if got.Linked != 2 || got.Changed != 2 || len(got.Warnings) != 0 {
		t.Errorf("result: %+v, want 2 linked, 2 changed, no warnings", got)
	}
	// The link reaches the skill's own file.
	data, err := os.ReadFile(filepath.Join(folder, ".claude", "skills", "unit-test", "SKILL.md"))
	if err != nil || !strings.Contains(string(data), "name: unit-test") {
		t.Errorf("reading SKILL.md through the link: %v %q", err, data)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(folder, ".claude", "skills", "unit-test"))
	wantDir, _ := filepath.EvalSymlinks(dir)
	if err != nil || resolved != wantDir {
		t.Errorf("the link resolves to %s (%v), want %s", resolved, err, wantDir)
	}
}

// Backend's skill entries are links into its .agents folder. The task's
// link names the entry, so the chain resolves inside the task's worktree.
func TestReconcileLinksASkillEntryThatIsALink(t *testing.T) {
	folder, repos := taskFolder(t, "backend")
	agents := filepath.Join(repos[0].Path, ".agents", "skills", "backfill-creator")
	mkdir(t, agents)
	symlink(t, "../../.agents/skills/backfill-creator", filepath.Join(repos[0].Path, ".claude", "skills", "backfill-creator"))
	// A link to a file, or to nothing, isn't a skill.
	if err := os.WriteFile(filepath.Join(repos[0].Path, ".agents", "notes.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	symlink(t, "../../.agents/notes.md", filepath.Join(repos[0].Path, ".claude", "skills", "notes"))
	symlink(t, "../../.agents/skills/gone", filepath.Join(repos[0].Path, ".claude", "skills", "gone"))

	Reconcile(folder, repos)

	want := map[string]string{"backfill-creator": "../../backend/.claude/skills/backfill-creator"}
	if l := links(t, folder); !reflect.DeepEqual(l, want) {
		t.Fatalf("links: %v, want %v", l, want)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(folder, ".claude", "skills", "backfill-creator"))
	wantDir, _ := filepath.EvalSymlinks(agents)
	if err != nil || resolved != wantDir {
		t.Errorf("the link resolves to %s (%v), want %s", resolved, err, wantDir)
	}
}

func TestReconcileKeepsTheFirstRepoOfTwoWithASkillOfOneName(t *testing.T) {
	folder, repos := taskFolder(t, "frontend", "backend") // frontend was added first
	skill(t, repos[0], "psql")
	skill(t, repos[1], "psql")

	got := Reconcile(folder, repos)

	want := map[string]string{"psql": "../../frontend/.claude/skills/psql"}
	if l := links(t, folder); !reflect.DeepEqual(l, want) {
		t.Fatalf("links: %v, want %v", l, want)
	}
	clash := []string{"skill psql in backend isn't linked: frontend has one by that name"}
	if !reflect.DeepEqual(got.Warnings, clash) {
		t.Errorf("warnings: %q, want %q", got.Warnings, clash)
	}
}

// The link already made stays, even when the repo it names is listed
// after the other.
func TestReconcileKeepsTheSkillAlreadyLinked(t *testing.T) {
	folder, repos := taskFolder(t, "frontend", "backend")
	skill(t, repos[1], "psql")
	Reconcile(folder, repos)
	skill(t, repos[0], "psql")

	got := Reconcile(folder, repos)

	want := map[string]string{"psql": "../../backend/.claude/skills/psql"}
	if l := links(t, folder); !reflect.DeepEqual(l, want) {
		t.Fatalf("links: %v, want %v", l, want)
	}
	clash := []string{"skill psql in frontend isn't linked: backend has one by that name"}
	if !reflect.DeepEqual(got.Warnings, clash) || got.Changed != 0 {
		t.Errorf("result: %+v, want no change and %q", got, clash)
	}
}

func TestReconcileLeavesARealFolderAtASkillsName(t *testing.T) {
	folder, repos := taskFolder(t, "backend")
	skill(t, repos[0], "psql")
	mine := filepath.Join(folder, ".claude", "skills", "psql")
	mkdir(t, mine)
	if err := os.WriteFile(filepath.Join(mine, "SKILL.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := Reconcile(folder, repos)

	if data, err := os.ReadFile(filepath.Join(mine, "SKILL.md")); err != nil || string(data) != "mine" {
		t.Errorf("the real folder changed: %v %q", err, data)
	}
	warn := []string{"skill psql in backend isn't linked: " + mine + " isn't a link wisp made"}
	if !reflect.DeepEqual(got.Warnings, warn) || got.Changed != 0 || got.Linked != 0 {
		t.Errorf("result: %+v, want nothing linked and %q", got, warn)
	}
}

// A link that wisp didn't make, as one to a folder outside the task, is
// left as it is too.
func TestReconcileLeavesALinkItDidntMake(t *testing.T) {
	folder, repos := taskFolder(t, "backend")
	skill(t, repos[0], "psql")
	elsewhere := t.TempDir()
	mine := filepath.Join(folder, ".claude", "skills", "psql")
	symlink(t, elsewhere, mine)
	symlink(t, elsewhere, filepath.Join(folder, ".claude", "skills", "other"))

	got := Reconcile(folder, repos)

	want := map[string]string{"psql": elsewhere, "other": elsewhere}
	if l := links(t, folder); !reflect.DeepEqual(l, want) {
		t.Fatalf("links: %v, want %v", l, want)
	}
	warn := []string{"skill psql in backend isn't linked: " + mine + " isn't a link wisp made"}
	if !reflect.DeepEqual(got.Warnings, warn) {
		t.Errorf("warnings: %q, want %q", got.Warnings, warn)
	}
}

func TestReconcileRemovesTheLinksOfARepoThatLeft(t *testing.T) {
	folder, repos := taskFolder(t, "backend", "frontend")
	skill(t, repos[0], "psql")
	skill(t, repos[1], "storybook")
	mine := filepath.Join(folder, ".claude", "skills", "notes")
	mkdir(t, mine)
	Reconcile(folder, repos)
	if err := os.RemoveAll(repos[0].Path); err != nil {
		t.Fatal(err)
	}

	got := Reconcile(folder, repos[1:])

	want := map[string]string{"storybook": "../../frontend/.claude/skills/storybook", "notes": ""}
	if l := links(t, folder); !reflect.DeepEqual(l, want) {
		t.Fatalf("links: %v, want %v", l, want)
	}
	if got.Changed != 1 || got.Linked != 1 || len(got.Warnings) != 0 {
		t.Errorf("result: %+v, want 1 changed, 1 linked, no warnings", got)
	}
}

func TestReconcileRemovesTheLinkOfASkillThatLeftItsRepo(t *testing.T) {
	folder, repos := taskFolder(t, "backend")
	dir := skill(t, repos[0], "psql")
	skill(t, repos[0], "unit-test")
	Reconcile(folder, repos)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}

	Reconcile(folder, repos)

	want := map[string]string{"unit-test": "../../backend/.claude/skills/unit-test"}
	if l := links(t, folder); !reflect.DeepEqual(l, want) {
		t.Fatalf("links: %v, want %v", l, want)
	}
}

// A link that points at the wrong repo's skill, as after the repo that
// had it left and another has one by that name, is pointed at the right one.
func TestReconcileRetargetsALinkToTheRepoThatHasTheSkill(t *testing.T) {
	folder, repos := taskFolder(t, "backend", "frontend")
	skill(t, repos[1], "psql")
	symlink(t, "../../backend/.claude/skills/psql", filepath.Join(folder, ".claude", "skills", "psql"))

	got := Reconcile(folder, repos)

	want := map[string]string{"psql": "../../frontend/.claude/skills/psql"}
	if l := links(t, folder); !reflect.DeepEqual(l, want) {
		t.Fatalf("links: %v, want %v", l, want)
	}
	if got.Changed != 1 || got.Linked != 1 {
		t.Errorf("result: %+v, want 1 changed, 1 linked", got)
	}
}

// In the old layout the worktree is the task's folder: its own
// .claude/skills is the repo's, and nothing is linked or removed.
func TestReconcileLinksNothingInTheOldLayout(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "backend-old")
	repo := Repo{Name: "backend", Path: folder}
	mkdir(t, filepath.Join(folder, ".agents", "skills", "backfill-creator"))
	symlink(t, "../../.agents/skills/backfill-creator", filepath.Join(folder, ".claude", "skills", "backfill-creator"))
	skill(t, repo, "psql")

	got := Reconcile(folder, []Repo{repo})

	want := map[string]string{"backfill-creator": "../../.agents/skills/backfill-creator", "psql": ""}
	if l := links(t, folder); !reflect.DeepEqual(l, want) {
		t.Fatalf("the repo's skills changed: %v, want %v", l, want)
	}
	if !reflect.DeepEqual(got, Result{}) {
		t.Errorf("result: %+v, want none", got)
	}
}

func TestReconcileTwiceChangesNothingTheSecondTime(t *testing.T) {
	folder, repos := taskFolder(t, "backend", "frontend")
	skill(t, repos[0], "psql")
	skill(t, repos[1], "storybook")
	Reconcile(folder, repos)
	before := links(t, folder)

	got := Reconcile(folder, repos)

	if l := links(t, folder); !reflect.DeepEqual(l, before) {
		t.Errorf("links: %v, then %v", before, l)
	}
	if got.Changed != 0 || got.Linked != 2 || len(got.Warnings) != 0 {
		t.Errorf("second run: %+v, want 2 linked and nothing else", got)
	}
}

// A task whose repos have no skills gets no .claude/skills folder.
func TestReconcileMakesNoFolderWithoutSkills(t *testing.T) {
	folder, repos := taskFolder(t, "backend")

	Reconcile(folder, repos)

	if _, err := os.Lstat(filepath.Join(folder, ".claude", "skills")); !os.IsNotExist(err) {
		t.Errorf("a skills folder was made: %v", err)
	}
}
