package rename

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/domain-platform-policy/check"
	repoconfig "wisp/lib/domain-repo/config"
)

// The rename's steps check task/rename first: with no caller they refuse,
// and do nothing.
func TestRenameStepsRefuseWithoutACaller(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "mobile")
	s := Deps{Store: r.st}.steps()
	none := context.Background()
	var out bytes.Buffer
	if err := s.LinkConversations(none, x.id, x.folder, x.folder+"-2", &out); !errors.Is(err, check.ErrNoCaller) {
		t.Errorf("LinkConversations with no caller = %v, want ErrNoCaller", err)
	}
	if err := s.RunRenameHooks(none, x.id, "W", &out); !errors.Is(err, check.ErrNoCaller) {
		t.Errorf("RunRenameHooks with no caller = %v, want ErrNoCaller", err)
	}
}

// The after-worktree-rename hooks run in each worktree, the global ones
// then the repo's, with WISP_OLD_NAME; one that fails is a warning on the
// run's lines, and the others run.
func TestRenameHooksRunInEachWorktree(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "mobile", "tools")
	cfg := Config{Repo: repoconfig.Section{
		Hooks: map[string][]string{"after-worktree-rename": {`echo "global $WISP_OLD_NAME" >> ran`}},
		Repos: map[string]repoconfig.RepoConfig{"github.com/acme/tools": {Hooks: map[string][]string{"after-worktree-rename": {"echo tools >> ran", "exit 3"}}}},
	}}
	s := Deps{Store: r.st, Config: cfg}.steps()
	var out bytes.Buffer
	if err := s.RunRenameHooks(actor.With(context.Background(), asUser), x.id, "W", &out); err != nil {
		t.Fatal(err)
	}
	for repo, want := range map[string]string{"mobile": "global W\n", "tools": "global W\ntools\n"} {
		got, err := os.ReadFile(filepath.Join(x.paths[repo], "ran"))
		if err != nil || string(got) != want {
			t.Errorf("%s ran %q (%v), want %q", repo, got, err, want)
		}
	}
	if got := out.String(); !strings.HasPrefix(got, "wisp: warning: tools/X: ") || strings.Count(got, "\n") != 1 {
		t.Errorf("lines = %q, want one warning for tools/X", got)
	}
}

// Once a rename completes, wherever it ran, it says how to bring the
// task back, on the run's stdout, as wisp rename said once its run ended.
func TestACompletedRenameSaysHowToBringItBack(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "mobile")
	got, err := r.rename(asUser, x, r.input(x, "Y", false))
	if err != nil {
		t.Fatal(err)
	}
	var out, stdout bytes.Buffer
	Workflow(Deps{Store: r.st}).Completed(context.Background(), r.st, got, &out, &stdout)
	if want := "wisp: bring it back with wisp resume Y\n"; stdout.String() != want || out.Len() != 0 {
		t.Errorf("stdout %q, stderr %q; want %q alone", stdout.String(), out.String(), want)
	}
}
