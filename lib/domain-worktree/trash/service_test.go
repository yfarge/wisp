package trash

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git/gittest"
)

var (
	taskP = qid.Qid(qidtest.ID[qid.Task](1))

	asUser = actor.With(context.Background(), actor.Actor{Kind: actor.User})
	// asAgentOfP is P's agent, whose scope is P alone.
	asAgentOfP = actor.With(context.Background(), actor.Actor{Kind: actor.Agent, TaskID: string(taskP),
		Scope: actor.Scope{Tasks: []string{string(taskP)}}})
	byAgentOfP = worktree.AddedBy{Kind: actor.Agent, TaskID: string(taskP)}
)

// tasksFolder is a tasks folder holding a worktree of a clone with a
// remote, on branch feat, and the trash beside it, as wisp lays them out.
func tasksFolder(t *testing.T) (w worktree.Worktree, trashDir string) {
	t.Helper()
	_, clone, _ := gittest.RemoteRepos(t)
	tasks := t.TempDir()
	path := filepath.Join(tasks, "P", "backend")
	gittest.Run(t, clone, "worktree", "add", "-q", "-b", "feat", path)
	w = worktree.Worktree{ID: worktree.NewID(trashNow), RepoName: "backend", Name: "P", Path: path}
	return w, filepath.Join(tasks, ".trash")
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEveryServiceRefusesWithoutACaller(t *testing.T) {
	w, trashDir := tasksFolder(t)
	if _, err := Worktree(context.Background(), taskP, w, "P/backend", trashDir, false, false, trashNow); !errors.Is(err, check.ErrNoCaller) {
		t.Errorf("Worktree with no caller = %v, want ErrNoCaller", err)
	}
	if !worktree.IsWorktree(w.Path) {
		t.Error("Worktree with no caller moved the worktree")
	}
}

// P's agent may trash a worktree its task's agents added to P, but not
// one the user added, and never with force.
func TestTheServicesCheckTheirKeys(t *testing.T) {
	w, trashDir := tasksFolder(t)
	const notAdded = "agents can't remove that worktree: their task's agents didn't add it; ask the user"
	if _, err := Worktree(asAgentOfP, taskP, w, "P/backend", trashDir, false, false, trashNow); err == nil || err.Error() != notAdded {
		t.Errorf("Worktree the user added = %v, want %q", err, notAdded)
	}
	w.AddedBy = byAgentOfP
	const forced = "agents can't force a remove: it throws away unsaved work; ask the user"
	if _, err := Worktree(asAgentOfP, taskP, w, "P/backend", trashDir, true, false, trashNow); err == nil || err.Error() != forced {
		t.Errorf("Worktree forced = %v, want %q", err, forced)
	}
	// Letting unpushed commits through is forcing too, as wisp remove
	// --allow-unpushed is.
	if _, err := Worktree(asAgentOfP, taskP, w, "P/backend", trashDir, false, true, trashNow); err == nil || err.Error() != forced {
		t.Errorf("Worktree allowing unpushed commits = %v, want %q", err, forced)
	}
	if !worktree.IsWorktree(w.Path) {
		t.Fatal("a refused Worktree moved the worktree")
	}
	entry, err := Worktree(asAgentOfP, taskP, w, "P/backend", trashDir, false, false, trashNow)
	if err != nil || entry != filepath.Join(trashDir, "backend-P-20261207-150405") {
		t.Errorf("Worktree its task's agent added = %q, %v; want it in the trash", entry, err)
	}
}

func TestTrashRefusesUnsavedWorkUnlessForced(t *testing.T) {
	w, trashDir := tasksFolder(t)
	write(t, filepath.Join(w.Path, "notes.txt"), "mine")
	const dirty = "P/backend has 1 uncommitted change; push or commit them, archive it (wisp archive), or pass --force"
	for _, allowUnpushed := range []bool{false, true} {
		_, err := Worktree(asUser, taskP, w, "P/backend", trashDir, false, allowUnpushed, trashNow)
		if err == nil || err.Error() != dirty || errs.CodeOf(err) != errs.Conflict {
			t.Errorf("allowUnpushed %v: Worktree with a changed file = %v, want the conflict %q", allowUnpushed, err, dirty)
		}
	}
	if !worktree.IsWorktree(w.Path) {
		t.Fatal("a refused Worktree moved the worktree")
	}
	entry, err := Worktree(asUser, taskP, w, "P/backend", trashDir, true, false, trashNow)
	if err != nil || entry == "" {
		t.Fatalf("Worktree forced = %q, %v; want it in the trash", entry, err)
	}
	if worktree.Exists(w.Path) {
		t.Error("the worktree is still there")
	}
	if _, err := os.Stat(filepath.Join(entry, "notes.txt")); err != nil {
		t.Errorf("the unsaved file isn't in the trash entry: %v", err)
	}
}

// Unpushed commits on a branch go through when allowed: the branch keeps
// them.
func TestTrashLetsUnpushedCommitsThroughWhenAllowed(t *testing.T) {
	w, trashDir := tasksFolder(t)
	gittest.Run(t, w.Path, "commit", "-q", "--allow-empty", "-m", "mine")
	const unpushed = "P/backend has 1 commit on no remote; push or commit them, archive it (wisp archive), or pass --force"
	if _, err := Worktree(asUser, taskP, w, "P/backend", trashDir, false, false, trashNow); err == nil || err.Error() != unpushed {
		t.Errorf("Worktree = %v, want %q", err, unpushed)
	}
	if entry, err := Worktree(asUser, taskP, w, "P/backend", trashDir, false, true, trashNow); err != nil || entry == "" {
		t.Errorf("Worktree allowing unpushed commits = %q, %v; want it in the trash", entry, err)
	}
}

// Outside the folder that holds the trash, wisp deletes nothing itself:
// git removes a worktree, and a plain folder is left where it is.
func TestTrashOutsideItsFolderLeavesItToGit(t *testing.T) {
	_, clone, _ := gittest.RemoteRepos(t)
	elsewhere := filepath.Join(t.TempDir(), "backend")
	gittest.Run(t, clone, "worktree", "add", "-q", "-b", "feat", elsewhere)
	trashDir := filepath.Join(t.TempDir(), ".trash")
	w := worktree.Worktree{ID: worktree.NewID(trashNow), RepoName: "backend", Name: "P", Path: elsewhere}
	entry, err := Worktree(asUser, taskP, w, "P/backend", trashDir, false, false, trashNow)
	if err != nil || entry != "" {
		t.Errorf("Worktree = %q, %v; want it removed here, no trash entry", entry, err)
	}
	if worktree.Exists(elsewhere) {
		t.Error("git left the worktree")
	}

	plain := filepath.Join(t.TempDir(), "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(plain, "notes.txt"), "mine")
	w.Path = plain
	// What it leaves, it says on the run's stderr: in wispd, its watchers'.
	var stderr strings.Builder
	got, err := Worktree(stdio.WithOutput(asUser, io.Discard, &stderr), taskP, w, "P/backend", trashDir, false, false, trashNow)
	said := stderr.String()
	if err != nil || got != "" || !worktree.Exists(filepath.Join(plain, "notes.txt")) {
		t.Errorf("a plain folder outside: %q, %v, kept %v; want it kept", got, err, worktree.Exists(plain))
	}
	if want := "wisp: left " + plain + " in place: it's outside " + filepath.Dir(trashDir) + "\n"; said != want {
		t.Errorf("said %q, want %q", said, want)
	}
}

func TestStartPurgeStartsOnlyForSomethingInTheTrash(t *testing.T) {
	empty, locked, full := t.TempDir(), t.TempDir(), t.TempDir()
	write(t, filepath.Join(locked, ".lock"), "")
	write(t, filepath.Join(full, "backend-P-20261207-150405"), "")
	started := 0
	start := func() error { started++; return nil }
	if err := StartPurge([]string{empty, locked, filepath.Join(empty, "none")}, start); err != nil || started != 0 {
		t.Errorf("an empty trash: %v, started %d times; want none", err, started)
	}
	if err := StartPurge([]string{empty, full}, start); err != nil || started != 1 {
		t.Errorf("an entry in the second trash: %v, started %d times; want once", err, started)
	}
	boom := errors.New("boom")
	if err := StartPurge([]string{full}, func() error { return boom }); !errors.Is(err, boom) {
		t.Errorf("a start that fails = %v, want its error", err)
	}
}

// The trashes are the tasks folder's, then the old root's when there is
// one; a path is trashed in the one of its own root.
func TestDirsAndDirFor(t *testing.T) {
	if got := Dirs("/t", ""); !slices.Equal(got, []string{"/t/.trash"}) {
		t.Errorf("Dirs without an old root = %q", got)
	}
	if got, want := Dirs("/t", "/o"), []string{"/t/.trash", "/o/.trash"}; !slices.Equal(got, want) {
		t.Errorf("Dirs = %q, want %q", got, want)
	}
	for _, c := range []struct{ path, want string }{
		{"/t/feat/backend", "/t/.trash"},
		{"/o/backend/feat", "/o/.trash"},
		{"/elsewhere/x", "/t/.trash"},
	} {
		if got := DirFor("/t", "/o", c.path); got != c.want {
			t.Errorf("DirFor(%s) = %s, want %s", c.path, got, c.want)
		}
	}
	if got := DirFor("/o/tasks", "/o", "/o/tasks/feat/backend"); got != "/o/tasks/.trash" {
		t.Errorf("DirFor of a task inside the old root = %s, want the tasks folder's trash", got)
	}
}
