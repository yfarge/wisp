package worktree

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/git/gittest"
	"wisp/lib/gateway/sqlite"
)

var (
	taskP = qid.Qid(qidtest.ID[qid.Task](1))
	taskU = qid.Qid(qidtest.ID[qid.Task](2))

	asUser = actor.With(context.Background(), actor.Actor{Kind: actor.User})
	// asAgentOfP is P's agent, whose scope is P alone.
	asAgentOfP = actor.With(context.Background(), actor.Actor{Kind: actor.Agent, TaskID: string(taskP),
		Scope: actor.Scope{Tasks: []string{string(taskP)}}})
)

// gitRepo makes a repo on main with one commit, in a folder of its own,
// and gives its path and that folder.
func gitRepo(t *testing.T) (repo, dir string) {
	t.Helper()
	dir = t.TempDir()
	repo = filepath.Join(dir, "repo")
	gittest.Run(t, dir, "init", "-q", "-b", "main", repo)
	gittest.Run(t, repo, "commit", "-q", "--allow-empty", "-m", "first")
	return repo, dir
}

// branchAt is the commit a branch is at, "" when there's no such branch.
func branchAt(repo, branch string) string {
	out, err := gittest.Try(repo, "rev-parse", "--verify", "-q", "refs/heads/"+branch)
	if err != nil {
		return ""
	}
	return string(out[:len(out)-1])
}

// checkout makes a worktree of repo at path on branch, as the user.
func checkout(t *testing.T, repo, path, branch string) Made {
	t.Helper()
	m, err := Checkout(asUser, taskP, repo, path, branch, "", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestEveryServiceRefusesWithoutACaller(t *testing.T) {
	st := testStore(t)
	repo, dir := gitRepo(t)
	made := filepath.Join(dir, "made")
	m := checkout(t, repo, made, "made")
	fresh := filepath.Join(dir, "fresh")
	gone := filepath.Join(dir, "gone")
	checkout(t, repo, gone, "gone")
	if err := os.RemoveAll(gone); err != nil { // deleted by hand: git still lists it
		t.Fatal(err)
	}
	gittest.Run(t, repo, "branch", "merged")
	w := mustInsert(t, st, newWorktree("backend", "P"))
	w.Path = gone
	moved := filepath.Join(dir, "moved")
	for _, c := range []struct {
		name string
		call func(context.Context) error
	}{
		{"Record", func(ctx context.Context) error { return Record(ctx, st.DB, taskP, newWorktree("backend", "P")) }},
		{"Checkout", func(ctx context.Context) error {
			_, err := Checkout(ctx, taskP, repo, fresh, "fresh", "", io.Discard)
			return err
		}},
		{"Uncheckout", func(ctx context.Context) error {
			return Uncheckout(ctx, taskP, NewID(time.Now()), "", repo, made, "made", m, nil)
		}},
		{"Forget", func(ctx context.Context) error { return Forget(ctx, taskP, *w, repo) }},
		{"DeleteBranch", func(ctx context.Context) error { return DeleteBranch(ctx, taskP, *w, repo, "merged", "main") }},
		{"DeleteRecord", func(ctx context.Context) error { return DeleteRecord(ctx, st.DB, taskP, *w) }},
		{"Repair", func(ctx context.Context) error { return Repair(ctx, check.Migrate, taskP, made, moved) }},
		{"RenameBranch", func(ctx context.Context) error { return RenameBranch(ctx, taskP, repo, "merged", "renamed") }},
	} {
		if err := c.call(context.Background()); !errors.Is(err, check.ErrNoCaller) {
			t.Errorf("%s with no caller = %v, want ErrNoCaller", c.name, err)
		}
	}
	if n := countWorktrees(t, st); n != 1 {
		t.Errorf("%d worktree rows, want the one", n)
	}
	if MissingBranch(context.Background(), repo, gone) != "gone" {
		t.Error("Forget with no caller made git forget the worktree")
	}
	if branchAt(repo, "merged") == "" || branchAt(repo, "renamed") != "" {
		t.Error("DeleteBranch or RenameBranch with no caller deleted or renamed the branch")
	}
	if Exists(fresh) || branchAt(repo, "fresh") != "" {
		t.Error("Checkout with no caller made a worktree or a branch")
	}
	if !IsWorktree(made) || branchAt(repo, "made") != m.Head {
		t.Error("Uncheckout with no caller removed the worktree or its branch")
	}
}

// Repair checks task/<why>, as the caller in the context: task/migrate
// refuses every agent, task/rename one outside its sub tasks.
func TestRepairChecksItsWhy(t *testing.T) {
	repo, dir := gitRepo(t)
	from, to := filepath.Join(dir, "feat"), filepath.Join(dir, "moved")
	checkout(t, repo, from, "feat")
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		why  check.Why
		task qid.Qid
		want string
	}{
		{check.Migrate, taskP, "agents can't migrate tasks: it moves every task's folders; ask the user"},
		{check.Rename, taskP, "agents can't rename a task: it moves the task's folder, branches and session under its agents; ask the user"},
		{check.Rename, taskU, "agents can't rename a task: it moves the task's folder, branches and session under its agents; ask the user"},
	} {
		if err := Repair(asAgentOfP, c.why, c.task, from, to); err == nil || err.Error() != c.want {
			t.Errorf("Repair for %s of %s as P's agent = %v, want %q", c.why, c.task, err, c.want)
		}
	}
	if LinkedAt(to) != probe.NotHappened {
		t.Error("a refused Repair repaired")
	}
}

// RenameBranch checks task/rename, as the caller in the context: an
// agent may rename its sub task's branch, not its own task's. It renames
// a branch checked out in a worktree, from the repo's main checkout; a
// branch renamed already is nothing to do, and its error is git's first
// line.
func TestRenameBranch(t *testing.T) {
	repo, dir := gitRepo(t)
	wt := filepath.Join(dir, "feat")
	checkout(t, repo, wt, "feat")
	const refused = "agents can't rename a task: it moves the task's folder, branches and session under its agents; ask the user"
	if err := RenameBranch(asAgentOfP, taskP, repo, "feat", "feat2"); err == nil || err.Error() != refused {
		t.Errorf("RenameBranch of P's as P's agent = %v, want %q", err, refused)
	}
	if branchAt(repo, "feat") == "" {
		t.Fatal("a refused RenameBranch renamed the branch")
	}
	asAgentOfPWithU := actor.With(context.Background(), actor.Actor{Kind: actor.Agent, TaskID: string(taskP),
		Scope: actor.Scope{Tasks: []string{string(taskP), string(taskU)}}})
	if err := RenameBranch(asAgentOfPWithU, taskU, repo, "feat", "feat2"); err != nil {
		t.Fatalf("RenameBranch of a sub task's = %v", err)
	}
	if branchAt(repo, "feat") != "" || branchAt(repo, "feat2") == "" || Branch(wt) != "feat2" {
		t.Errorf("after the rename: feat %q, feat2 %q, the worktree on %q; want feat2, checked out", branchAt(repo, "feat"), branchAt(repo, "feat2"), Branch(wt))
	}
	// Run again, it finds the branch renamed already: nothing to do.
	if err := RenameBranch(asUser, taskP, repo, "feat", "feat2"); err != nil {
		t.Errorf("RenameBranch again = %v, want nil: feat is feat2 already", err)
	}
	err := RenameBranch(asUser, taskP, repo, "none", "other")
	if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "none") {
		t.Errorf("RenameBranch of no branch = %v, want git's one line naming it", err)
	}
}

// A worktree moved by hand is still git's: SameWorktree tells it from
// another checkout, LinkedAt says git has it at its old place until
// Repair tells git where it is now. Moved back, as a migrate's undo moves
// it, Repair follows it back: with the repo's worktree.useRelativePaths
// too, whose links git rewrites relative to the old place (ledger 232).
func TestRepairFollowsAMove(t *testing.T) {
	for _, relative := range []bool{false, true} {
		t.Run(map[bool]string{false: "absolute gitdir", true: "relative gitdir"}[relative], func(t *testing.T) {
			repo, dir := gitRepo(t)
			from, to := filepath.Join(dir, "old", "feat"), filepath.Join(dir, "tasks", "feat", "repo")
			args := []string{"worktree", "add", "-q", "-b", "feat"}
			if relative {
				gittest.Run(t, repo, "config", "worktree.useRelativePaths", "true")
			}
			gittest.Run(t, repo, append(args, from)...)
			other := filepath.Join(dir, "other")
			checkout(t, repo, other, "other")
			if got := LinkedAt(from); got != probe.Happened {
				t.Errorf("before the move: LinkedAt = %s, want %s", got, probe.Happened)
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(from, to); err != nil {
				t.Fatal(err)
			}
			if got := LinkedAt(to); got != probe.NotHappened {
				t.Errorf("moved by hand: LinkedAt = %s, want %s", got, probe.NotHappened)
			}
			if !SameWorktree(from, to) || SameWorktree(other, to) || SameWorktree(from, dir) {
				t.Errorf("SameWorktree: moved %v, from another worktree's place %v, to a plain folder %v; want true, false, false",
					SameWorktree(from, to), SameWorktree(other, to), SameWorktree(from, dir))
			}
			if err := Repair(asUser, check.Migrate, taskP, from, to); err != nil {
				t.Fatal(err)
			}
			if got := LinkedAt(to); got != probe.Happened {
				t.Errorf("repaired: LinkedAt = %s, want %s", got, probe.Happened)
			}
			if !SameWorktree(from, to) {
				t.Error("repaired: SameWorktree = false, want true")
			}
			if list := gittest.Run(t, repo, "worktree", "list", "--porcelain"); !strings.Contains(list, "worktree "+paths.Real(to)+"\n") {
				t.Errorf("git lists\n%s\nwant %s", list, to)
			}
			if got := Branch(to); got != "feat" {
				t.Errorf("Branch after the repair = %q, want feat", got)
			}

			// Moved back, as a migrate's undo moves it.
			if err := os.Rename(to, from); err != nil {
				t.Fatal(err)
			}
			if err := Repair(asUser, check.Migrate, taskP, to, from); err != nil {
				t.Fatalf("Repair of the move back = %v", err)
			}
			if got := LinkedAt(from); got != probe.Happened {
				t.Errorf("moved back: LinkedAt = %s, want %s", got, probe.Happened)
			}
			if list := gittest.Run(t, repo, "worktree", "list", "--porcelain"); !strings.Contains(list, "worktree "+paths.Real(from)+"\n") || strings.Contains(list, "prunable") {
				t.Errorf("git lists\n%s\nwant %s, and nothing prunable", list, from)
			}
			if got := Branch(from); got != "feat" {
				t.Errorf("Branch after the move back = %q, want feat", got)
			}
			link, err := os.ReadFile(filepath.Join(from, ".git"))
			if err != nil {
				t.Fatal(err)
			}
			if gitdir := strings.TrimSpace(strings.TrimPrefix(string(link), "gitdir:")); filepath.IsAbs(gitdir) == relative {
				t.Errorf("the worktree's link is %q, want it relative %v", gitdir, relative)
			}
		})
	}
}

// MovedHere finds a worktree moved by hand at its new place, and says
// so only when each one there is the worktree git knows at its old one.
func TestMovedHere(t *testing.T) {
	repo, dir := gitRepo(t)
	from, to := filepath.Join(dir, "old", "feat"), filepath.Join(dir, "tasks", "feat", "repo")
	checkout(t, repo, from, "feat")
	other := filepath.Join(dir, "other")
	checkout(t, repo, other, "other")
	if got, err := MovedHere([]Move{{From: from, To: to}}); got != probe.Unknown || err != nil {
		t.Errorf("nothing moved: MovedHere = %s, %v; want %s, nil", got, err, probe.Unknown)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	gone := Move{From: filepath.Join(dir, "gone"), To: filepath.Join(dir, "tasks", "feat", "gone")}
	if got, err := MovedHere([]Move{{From: from, To: to}, gone}); got != probe.Happened || err != nil {
		t.Errorf("moved: MovedHere = %s, %v; want %s, nil", got, err, probe.Happened)
	}
	if got, err := MovedHere([]Move{gone, {From: other, To: to}}); got != probe.NotHappened || err != nil {
		t.Errorf("a worktree git knows elsewhere at the new place: MovedHere = %s, %v; want %s, nil", got, err, probe.NotHappened)
	}
}

// Repair leaves a folder git doesn't know, or none, as it is.
func TestRepairOfNoWorktreeIsNothing(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{plain, filepath.Join(dir, "none")} {
		if err := Repair(asUser, check.Migrate, taskP, filepath.Join(dir, "from"), to); err != nil {
			t.Errorf("Repair of %s = %v, want nil", to, err)
		}
		if got := LinkedAt(to); got != probe.NotHappened {
			t.Errorf("LinkedAt(%s) = %s, want %s", to, got, probe.NotHappened)
		}
	}
}

// Each service checks its key as the caller in the context: P's agent
// may add to P, and not to U, nor remove U's worktree.
func TestTheServicesCheckTheirKeys(t *testing.T) {
	st := testStore(t)
	repo, dir := gitRepo(t)
	made := filepath.Join(dir, "made")
	m := checkout(t, repo, made, "made")
	const addRepo = "agents can't add a repo to that task: it's outside their task and its sub tasks; ask the user"
	const remove = "agents can't remove that worktree: it's outside their task and its sub tasks; ask the user"

	if err := Record(asAgentOfP, st.DB, taskU, newWorktree("backend", "U")); err == nil || err.Error() != addRepo {
		t.Errorf("Record in U = %v, want %q", err, addRepo)
	}
	if _, err := Checkout(asAgentOfP, taskU, repo, filepath.Join(dir, "u"), "u", "", io.Discard); err == nil || err.Error() != addRepo {
		t.Errorf("Checkout in U = %v, want %q", err, addRepo)
	}
	if err := Uncheckout(asAgentOfP, taskU, NewID(time.Now()), string(taskP), repo, made, "made", m, nil); err == nil || err.Error() != remove {
		t.Errorf("Uncheckout in U = %v, want %q", err, remove)
	}
	if n := countWorktrees(t, st); n != 0 || Exists(filepath.Join(dir, "u")) || !IsWorktree(made) {
		t.Errorf("a refused service changed something: %d rows, u made %v, made kept %v", n, Exists(filepath.Join(dir, "u")), IsWorktree(made))
	}

	// In its own task it may, and Record keeps the id the plan gave.
	w := newWorktree("backend", "P")
	w.ID = NewID(time.Now())
	planned := w.ID
	if err := Record(asAgentOfP, st.DB, taskP, w); err != nil || w.ID != planned {
		t.Fatalf("Record in P = %v, id %s; want nil, the planned %s", err, w.ID, planned)
	}
	if got := mustResolve(t, st, "backend/P"); got.ID != planned {
		t.Errorf("recorded id = %s, want the planned %s", got.ID, planned)
	}
	// Not one its task's agents added, though in its own task.
	const notAdded = "agents can't remove that worktree: their task's agents didn't add it; ask the user"
	if err := Uncheckout(asAgentOfP, taskP, planned, "", repo, made, "made", m, nil); err == nil || err.Error() != notAdded {
		t.Errorf("Uncheckout in P of a worktree the user added = %v, want %q", err, notAdded)
	}
	if !IsWorktree(made) {
		t.Fatal("a refused Uncheckout removed the worktree")
	}
	if err := Uncheckout(asAgentOfP, taskP, planned, string(taskP), repo, made, "made", m, nil); err != nil {
		t.Errorf("Uncheckout in P = %v, want nil", err)
	}
}

func countWorktrees(t *testing.T, st *sqlite.Store) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow("SELECT count(*) FROM worktree").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCheckoutSaysWhatItMade(t *testing.T) {
	repo, dir := gitRepo(t)
	head := branchAt(repo, "main")

	m := checkout(t, repo, filepath.Join(dir, "new"), "new")
	if m != (Made{Head: head, BranchCreated: true}) {
		t.Errorf("a new branch: Made = %+v, want head %s, the branch created", m, head)
	}
	gittest.Run(t, repo, "branch", "old")
	m = checkout(t, repo, filepath.Join(dir, "old"), "old")
	if m != (Made{Head: head}) {
		t.Errorf("an existing branch: Made = %+v, want head %s, no branch created", m, head)
	}
}

// A Checkout tried again after one that made the worktree, then failed,
// gives the worktree it finds on the branch: its HEAD, and the branch as
// not made by it, so an undo keeps the branch.
func TestCheckoutCanBeTriedAgain(t *testing.T) {
	repo, dir := gitRepo(t)
	head := branchAt(repo, "main")
	path := filepath.Join(dir, "feat")
	checkout(t, repo, path, "feat")

	m, err := Checkout(asUser, taskP, repo, path, "feat", "", io.Discard)
	if err != nil || m != (Made{Head: head, Found: true}) {
		t.Errorf("Checkout again = %+v, %v; want head %s, found there, no branch created", m, err, head)
	}
	// Anything else at the path is still git's error.
	plain := filepath.Join(dir, "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plain, "x"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Checkout(asUser, taskP, repo, plain, "plain", "", io.Discard); err == nil {
		t.Error("Checkout over a folder with a file in it = nil, want git's error")
	}
	if _, err := Checkout(asUser, taskP, repo, path, "other", "", io.Discard); err == nil {
		t.Error("Checkout over a worktree on another branch = nil, want git's error")
	}
}

// git worktree add exits non-zero when a post-checkout hook fails, with
// the worktree made. Checkout then gives what this try made, the branch
// counted as new, and says git's failure as a warning on out: a later undo
// removes the worktree and branch it made, rather than parking on them as
// found.
func TestCheckoutWithAFailingPostCheckoutHookGivesWhatItMade(t *testing.T) {
	repo, dir := gitRepo(t)
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho the hook failed >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "feat")

	var m Made
	var err error
	var out strings.Builder
	stderr := stderrOf(t, func() { m, err = Checkout(asUser, taskP, repo, path, "feat", "", &out) })
	if err != nil || m != (Made{Head: branchAt(repo, "feat"), BranchCreated: true}) || m.Head == "" {
		t.Fatalf("Checkout = %+v, %v; want what it made: head %s, the branch new", m, err, branchAt(repo, "feat"))
	}
	if warned := out.String(); !strings.Contains(warned, "wisp: warning: ") || !strings.Contains(warned, path) {
		t.Errorf("it warned %q on out; want a warning naming %s", warned, path)
	}
	if strings.Contains(stderr, "wisp: warning: ") {
		t.Errorf("it warned on stderr too: %q", stderr)
	}
	if err := Uncheckout(asUser, taskP, "", "", repo, path, "feat", m, nil); err != nil {
		t.Fatalf("Uncheckout = %v", err)
	}
	if Exists(path) || branchAt(repo, "feat") != "" {
		t.Errorf("after Uncheckout: worktree there %v, branch at %q; want both gone", Exists(path), branchAt(repo, "feat"))
	}
}

// stderrOf runs f and gives what it wrote to stderr.
func stderrOf(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = w
	done := make(chan string)
	go func() { b, _ := io.ReadAll(r); done <- string(b) }()
	f()
	os.Stderr = saved
	w.Close()
	return <-done
}

func TestCheckedOut(t *testing.T) {
	repo, dir := gitRepo(t)
	on := filepath.Join(dir, "on")
	checkout(t, repo, on, "feat")
	plain := filepath.Join(dir, "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, path string
		want       probe.Outcome
	}{
		{"a worktree on the branch", on, probe.Happened},
		{"nothing", filepath.Join(dir, "none"), probe.NotHappened},
		{"a plain folder", plain, probe.Unknown},
		{"the main checkout, on another branch", repo, probe.Unknown},
	} {
		if got := CheckedOut(c.path, "feat"); got != c.want {
			t.Errorf("%s: CheckedOut = %s, want %s", c.name, got, c.want)
		}
	}
	other := filepath.Join(dir, "other")
	checkout(t, repo, other, "other")
	if got := CheckedOut(other, "feat"); got != probe.Unknown {
		t.Errorf("a worktree on another branch: CheckedOut = %s, want unknown", got)
	}
}

func TestUncheckoutRemovesWhatAddMade(t *testing.T) {
	repo, dir := gitRepo(t)
	path := filepath.Join(dir, "feat")
	m := checkout(t, repo, path, "feat")
	// Setup's files, which git ignores, go with it.
	if err := os.WriteFile(filepath.Join(path, ".gitignore"), []byte("node_modules\n.gitignore\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "node_modules", "x"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := Uncheckout(asUser, taskP, NewID(time.Now()), "", repo, path, "feat", m, nil); err != nil {
		t.Fatal(err)
	}
	if Exists(path) || branchAt(repo, "feat") != "" {
		t.Errorf("after Uncheckout: the folder is there %v, the branch is at %q; want both gone", Exists(path), branchAt(repo, "feat"))
	}
	if out := gittest.Run(t, repo, "worktree", "list", "--porcelain"); strings.Contains(out+"\n", "/feat\n") {
		t.Errorf("git still lists the worktree:\n%s", out)
	}
	// Undone already is done.
	if err := Uncheckout(asUser, taskP, NewID(time.Now()), "", repo, path, "feat", m, nil); err != nil {
		t.Errorf("Uncheckout again = %v, want nil", err)
	}
}

// With a discard, Uncheckout moves the folder out of the way rather than
// delete it, ignored files and all, then git forgets the worktree it
// left registered, and the branch it made goes. Called again, with the
// folder gone, it does nothing more.
func TestUncheckoutDiscardsTheFolder(t *testing.T) {
	repo, dir := gitRepo(t)
	path := filepath.Join(dir, "feat")
	m := checkout(t, repo, path, "feat")
	if err := os.WriteFile(filepath.Join(path, ".gitignore"), []byte("node_modules\n.gitignore\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "node_modules", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(dir, "moved")
	discard := func(p string) error { return os.Rename(p, moved) }

	for range 2 {
		if err := Uncheckout(asUser, taskP, NewID(time.Now()), "", repo, path, "feat", m, discard); err != nil {
			t.Fatal(err)
		}
	}
	if Exists(path) || branchAt(repo, "feat") != "" {
		t.Errorf("after Uncheckout: the folder is there %v, the branch is at %q; want both gone", Exists(path), branchAt(repo, "feat"))
	}
	if !Exists(filepath.Join(moved, "node_modules", "x")) {
		t.Error("the ignored files went; want them moved with the folder")
	}
	if out := gittest.Run(t, repo, "worktree", "list", "--porcelain"); strings.Contains(out+"\n", "/feat\n") {
		t.Errorf("git still lists the worktree:\n%s", out)
	}
}

func TestUncheckoutRefusesAChangedWorktree(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(t *testing.T, path string)
	}{
		{"an edited file", func(t *testing.T, path string) {
			if err := os.WriteFile(filepath.Join(path, "notes.txt"), []byte("mine"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"a new commit", func(t *testing.T, path string) {
			gittest.Run(t, path, "commit", "-q", "--allow-empty", "-m", "mine")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, dir := gitRepo(t)
			path := filepath.Join(dir, "feat")
			m := checkout(t, repo, path, "feat")
			c.change(t, path)
			head := branchAt(repo, "feat")

			err := Uncheckout(asUser, taskP, NewID(time.Now()), "", repo, path, "feat", m, nil)
			if errs.CodeOf(err) != errs.Conflict {
				t.Errorf("Uncheckout = %v, want a conflict", err)
			}
			if !IsWorktree(path) || branchAt(repo, "feat") != head {
				t.Errorf("after a refused Uncheckout: worktree kept %v, branch at %q; want both as they were (%s)",
					IsWorktree(path), branchAt(repo, "feat"), head)
			}
		})
	}
}

func TestUncheckoutKeepsABranchThatExistedBefore(t *testing.T) {
	repo, dir := gitRepo(t)
	gittest.Run(t, repo, "branch", "feat")
	head := branchAt(repo, "feat")
	path := filepath.Join(dir, "feat")
	m := checkout(t, repo, path, "feat")

	if err := Uncheckout(asUser, taskP, NewID(time.Now()), "", repo, path, "feat", m, nil); err != nil {
		t.Fatal(err)
	}
	if Exists(path) || branchAt(repo, "feat") != head {
		t.Errorf("after Uncheckout: the folder is there %v, the branch at %q; want the folder gone, the branch kept at %s",
			Exists(path), branchAt(repo, "feat"), head)
	}
}

// P's agent may remove only what its task's agents added to P: a worktree
// the user added to P is refused, with nothing changed, and one P's agent
// added goes.
func TestTheRemoveServicesCheckTheirKey(t *testing.T) {
	st := testStore(t)
	repo, dir := gitRepo(t)
	gone := filepath.Join(dir, "gone")
	checkout(t, repo, gone, "gone")
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, repo, "branch", "merged")
	users := mustInsert(t, st, newWorktree("backend", "P"))
	users.Path = gone
	const notAdded = "agents can't remove that worktree: their task's agents didn't add it; ask the user"
	for _, c := range []struct {
		name string
		call func(context.Context, Worktree) error
	}{
		{"Forget", func(ctx context.Context, w Worktree) error { return Forget(ctx, taskP, w, repo) }},
		{"DeleteBranch", func(ctx context.Context, w Worktree) error {
			return DeleteBranch(ctx, taskP, w, repo, "merged", "main")
		}},
		{"DeleteRecord", func(ctx context.Context, w Worktree) error { return DeleteRecord(ctx, st.DB, taskP, w) }},
	} {
		if err := c.call(asAgentOfP, *users); err == nil || err.Error() != notAdded {
			t.Errorf("%s of a worktree the user added = %v, want %q", c.name, err, notAdded)
		}
	}
	if MissingBranch(context.Background(), repo, gone) != "gone" || branchAt(repo, "merged") == "" || countWorktrees(t, st) != 1 {
		t.Fatal("a refused service changed something")
	}

	// DeleteRecord reads who added the worktree from its row, not from
	// what it's given.
	claimed := *users
	claimed.AddedBy = AddedBy{Kind: "agent", TaskID: string(taskP)}
	if err := DeleteRecord(asAgentOfP, st.DB, taskP, claimed); err == nil || err.Error() != notAdded {
		t.Errorf("DeleteRecord of a worktree said to be P's agent's = %v, want %q", err, notAdded)
	}

	agents := newWorktree("backend", "Q")
	agents.AddedBy = AddedBy{Kind: "agent", TaskID: string(taskP)}
	mustInsert(t, st, agents)
	agents.Path = gone
	if err := Forget(asAgentOfP, taskP, *agents, repo); err != nil {
		t.Errorf("Forget = %v", err)
	}
	if MissingBranch(context.Background(), repo, gone) != "" {
		t.Error("Forget left git's record of the worktree deleted by hand")
	}
	if err := DeleteBranch(asAgentOfP, taskP, *agents, repo, "merged", "main"); err != nil {
		t.Errorf("DeleteBranch = %v", err)
	}
	if branchAt(repo, "merged") != "" {
		t.Error("DeleteBranch kept a merged branch")
	}
	if err := DeleteRecord(asAgentOfP, st.DB, taskP, *agents); err != nil {
		t.Errorf("DeleteRecord = %v", err)
	}
	if n := countWorktrees(t, st); n != 1 {
		t.Errorf("%d worktree rows, want the user's one left", n)
	}
	// A row already gone is done.
	if err := DeleteRecord(asAgentOfP, st.DB, taskP, *agents); err != nil {
		t.Errorf("DeleteRecord again = %v, want nil", err)
	}
}

func TestDeleteBranchKeepsAnUnmergedOne(t *testing.T) {
	repo, dir := gitRepo(t)
	path := filepath.Join(dir, "feat")
	checkout(t, repo, path, "feat")
	gittest.Run(t, path, "commit", "-q", "--allow-empty", "-m", "mine")
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	ForgetMissing(context.Background(), repo, path)
	err := DeleteBranch(asUser, taskP, Worktree{ID: NewID(time.Now())}, repo, "feat", "main")
	if err == nil || !strings.Contains(err.Error(), "feat has commits that aren't in main") {
		t.Errorf("DeleteBranch = %v, want it kept for its commits", err)
	}
	if branchAt(repo, "feat") == "" {
		t.Error("an unmerged branch was deleted")
	}
}

func TestGone(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	for _, c := range []struct {
		name, path string
		want       probe.Outcome
	}{
		{"nothing there", filepath.Join(dir, "none"), probe.Happened},
		{"a folder", dir, probe.NotHappened},
		{"a file", file, probe.NotHappened},
		{"a path it can't read", filepath.Join(locked, "x"), probe.Unknown},
	} {
		if got := Gone(c.path); got != c.want {
			t.Errorf("%s: Gone = %s, want %s", c.name, got, c.want)
		}
	}
}

// Forgotten is Forget's probe: whether git still records a worktree whose
// folder is gone.
func TestForgotten(t *testing.T) {
	repo, dir := gitRepo(t)
	path := filepath.Join(dir, "feat")
	checkout(t, repo, path, "feat")
	if got := Forgotten(context.Background(), repo, path); got != probe.Happened {
		t.Errorf("a worktree that is there: Forgotten = %s, want %s: Forget leaves it", got, probe.Happened)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if got := Forgotten(context.Background(), repo, path); got != probe.NotHappened {
		t.Errorf("a worktree deleted by hand: Forgotten = %s, want %s", got, probe.NotHappened)
	}
	if got := Forgotten(context.Background(), "", path); got != probe.Happened {
		t.Errorf("no repo: Forgotten = %s, want %s: there is nothing to forget", got, probe.Happened)
	}
	if err := Forget(asUser, taskP, Worktree{ID: NewID(time.Now()), Path: path}, repo); err != nil {
		t.Fatal(err)
	}
	if got := Forgotten(context.Background(), repo, path); got != probe.Happened {
		t.Errorf("after Forget: Forgotten = %s, want %s", got, probe.Happened)
	}
}

// remoteWorktree makes a worktree on branch feat of a clone with a remote,
// so a commit in it is on no remote until pushed.
func remoteWorktree(t *testing.T) string {
	t.Helper()
	_, clone, _ := gittest.RemoteRepos(t)
	path := filepath.Join(t.TempDir(), "feat")
	gittest.Run(t, clone, "worktree", "add", "-q", "-b", "feat", path)
	return path
}

func TestUnsavedInCountsChangesAndUnpushedCommits(t *testing.T) {
	path := remoteWorktree(t)
	if u, err := UnsavedIn(context.Background(), path); err != nil || u != (Unsaved{}) {
		t.Errorf("clean: UnsavedIn = %+v, %v; want none", u, err)
	}
	gittest.Run(t, path, "commit", "-q", "--allow-empty", "-m", "one")
	gittest.Run(t, path, "commit", "-q", "--allow-empty", "-m", "two")
	for _, f := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(path, f), []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if u, err := UnsavedIn(context.Background(), path); err != nil || u != (Unsaved{Dirty: 3, Unpushed: 2}) {
		t.Errorf("UnsavedIn = %+v, %v; want 3 dirty, 2 unpushed", u, err)
	}
}

func TestRefuseUnsaved(t *testing.T) {
	path := remoteWorktree(t)
	if err := RefuseUnsaved(context.Background(), path, "T/backend", false); err != nil {
		t.Errorf("clean: %v", err)
	}
	if err := RefuseUnsaved(context.Background(), filepath.Join(t.TempDir(), "none"), "T/backend", false); err != nil {
		t.Errorf("no checkout there: %v, want nil", err)
	}

	gittest.Run(t, path, "commit", "-q", "--allow-empty", "-m", "one")
	const unpushed = "T/backend has 1 commit on no remote; push or commit them, archive it (wisp archive), or pass --force"
	if err := RefuseUnsaved(context.Background(), path, "T/backend", false); err == nil || err.Error() != unpushed || errs.CodeOf(err) != errs.Conflict {
		t.Errorf("unpushed: %v, want the conflict %q", err, unpushed)
	}
	if err := RefuseUnsaved(context.Background(), path, "T/backend", true); err != nil {
		t.Errorf("unpushed, allowed: %v, want nil", err)
	}

	for _, f := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(path, f), []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const both = "T/backend has 2 uncommitted changes and 1 commit on no remote; push or commit them, archive it (wisp archive), or pass --force"
	if err := RefuseUnsaved(context.Background(), path, "T/backend", false); err == nil || err.Error() != both {
		t.Errorf("dirty and unpushed: %v, want %q", err, both)
	}
	const dirty = "T/backend has 2 uncommitted changes; push or commit them, archive it (wisp archive), or pass --force"
	if err := RefuseUnsaved(context.Background(), path, "T/backend", true); err == nil || err.Error() != dirty {
		t.Errorf("dirty, unpushed allowed: %v, want %q", err, dirty)
	}

	// Only a branch keeps unpushed commits once the worktree goes.
	gittest.Run(t, path, "checkout", "-q", "--detach")
	for _, f := range []string{"a", "b"} {
		if err := os.Remove(filepath.Join(path, f)); err != nil {
			t.Fatal(err)
		}
	}
	const detached = "T/backend has 1 commit on a detached HEAD, which no branch keeps; check out a branch, or pass --force"
	if err := RefuseUnsaved(context.Background(), path, "T/backend", true); err == nil || err.Error() != detached {
		t.Errorf("detached, unpushed allowed: %v, want %q", err, detached)
	}
}

func TestRefuseUnsavedWhenGitCantSayWhatWouldBeLost(t *testing.T) {
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, ".git"), []byte("gitdir: /nowhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := UnsavedIn(context.Background(), broken); err == nil {
		t.Fatal("UnsavedIn of a broken worktree: no error")
	}
	err := RefuseUnsaved(context.Background(), broken, "T/backend", false)
	if err == nil || !strings.HasPrefix(err.Error(), "couldn't check T/backend for unsaved work (git status: ") ||
		!strings.HasSuffix(err.Error(), "); pass --force to remove it anyway") || errs.CodeOf(err) != errs.Conflict {
		t.Errorf("RefuseUnsaved = %v", err)
	}
}
