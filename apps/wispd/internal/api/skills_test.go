package api_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/wire"
)

// POST /v1/skills/link links every task's skills as install-hooks did
// itself: feat-x has a repo with a skill, so it gets one link and is
// the only task named; other has none, and nothing to say.
func TestLinkSkillsLinksEveryTasksSkills(t *testing.T) {
	d := fixture(t)
	skill := filepath.Join(d.tasksDir, "feat-x", "backend", ".claude", "skills", "psql")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := d.client(d.home, "", "").LinkSkills(t.Context(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	want := wire.SkillsLinked{Tasks: []wire.LinkedSkills{{Name: "feat-x", Linked: 1, Changed: true}}}
	if len(got.Tasks) != 1 || got.Tasks[0].Name != "feat-x" || got.Tasks[0].Linked != 1 || !got.Tasks[0].Changed || len(got.Tasks[0].Warnings) != 0 {
		t.Errorf("link = %+v, want %+v", got, want)
	}
	link, err := os.Readlink(filepath.Join(d.tasksDir, "feat-x", ".claude", "skills", "psql"))
	if err != nil || !strings.HasSuffix(link, filepath.Join("backend", ".claude", "skills", "psql")) {
		t.Errorf("feat-x's psql link = %q, %v", link, err)
	}
	if _, err := os.Lstat(filepath.Join(d.tasksDir, "other", ".claude", "skills")); !os.IsNotExist(err) {
		t.Errorf("other has a skills folder: %v", err)
	}
	again, err := d.client(d.home, "", "").LinkSkills(t.Context(), 5*time.Second)
	if err != nil || len(again.Tasks) != 0 {
		t.Errorf("a second link = %+v, %v, want nothing changed", again, err)
	}
}

// A task whose skills clash says so in Warnings, the line LinkSkills wrote,
// without its newline.
func TestLinkSkillsGivesATasksWarnings(t *testing.T) {
	d := fixture(t)
	for _, repo := range []string{"backend", "frontend"} {
		if err := os.MkdirAll(filepath.Join(d.tasksDir, "feat-x", repo, ".claude", "skills", "psql"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.client(d.home, "", "").LinkSkills(t.Context(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	clash := "wisp: skill psql in frontend isn't linked: backend has one by that name"
	if len(got.Tasks) != 1 || got.Tasks[0].Linked != 1 || !got.Tasks[0].Changed || !slices.Equal(got.Tasks[0].Warnings, []string{clash}) {
		t.Errorf("link = %+v, want feat-x with 1 linked and the warning %q", got, clash)
	}
}

// An agent may not link skills, as it may not install hooks.
func TestLinkSkillsRefusesAnAgent(t *testing.T) {
	d := fixture(t)
	_, err := d.clientWithEnv(map[string]string{"AI_AGENT": "claude-code"}).LinkSkills(t.Context(), 5*time.Second)
	if !isCode(err, errs.RefusedForAgent) {
		t.Errorf("an agent's link = %v, want refused", err)
	}
}

// A task whose only skill link is stale loses it: a change with nothing
// linked, named with Linked 0 and Changed, so install-hooks says
// "linked 0 skills" as it always has.
func TestLinkSkillsNamesATaskWhoseLinksWereOnlyRemoved(t *testing.T) {
	d := fixture(t)
	skill := filepath.Join(d.tasksDir, "feat-x", "backend", ".claude", "skills", "psql")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatal(err)
	}
	c := d.client(d.home, "", "")
	if _, err := c.LinkSkills(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(skill); err != nil {
		t.Fatal(err)
	}
	got, err := c.LinkSkills(t.Context(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tasks) != 1 || got.Tasks[0].Name != "feat-x" || got.Tasks[0].Linked != 0 || !got.Tasks[0].Changed {
		t.Errorf("link = %+v, want feat-x with 0 linked, changed", got)
	}
}
