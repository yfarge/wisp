package task_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

var (
	at     = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	asUser = actor.With(context.Background(), actor.Actor{Kind: actor.User})
)

// agentOf is the context of an agent of the task id, with that task and
// sub alone in its scope.
func agentOf(id task.ID, sub ...task.ID) context.Context {
	scope := []string{string(id)}
	for _, s := range sub {
		scope = append(scope, string(s))
	}
	return actor.With(context.Background(), actor.Actor{Kind: actor.Agent, TaskID: string(id), Pane: "qid::pane:p",
		AgentID: "qid::agent:a", Scope: actor.Scope{Tasks: scope}})
}

// planned is an add's records for a task called name in /t/<name>, with a
// worktree of each repo, each with the id a plan gives it.
func planned(name string, checked task.ID, repos ...string) task.NewRecords {
	r := task.NewRecords{TaskID: newTaskID(), Name: name, Folder: "/t/" + name, CreatedAt: at, Checked: checked}
	for _, repo := range repos {
		r.Worktrees = append(r.Worktrees, worktree.Worktree{ID: worktree.NewID(at), Repo: "github.com/acme/" + repo,
			RepoName: repo, Name: name, Path: "/t/" + name + "/" + repo, CreatedAt: at})
	}
	return r
}

func newTaskID() task.ID { return qid.NewOf[qid.Task](time.Now()) }

// createRecords is CreateRecords as ctx's caller, in a transaction of its
// own.
func createRecords(st *sqlite.Store, ctx context.Context, r task.NewRecords) (bool, error) {
	return inTx(st, func(tx sqlite.Tx) (bool, error) { return task.CreateRecords(ctx, tx, r) })
}

func inTx(st *sqlite.Store, f func(tx sqlite.Tx) (bool, error)) (bool, error) {
	tx, err := st.DB.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	made, err := f(tx)
	if err != nil {
		return made, err
	}
	return made, tx.Commit()
}

// mustCreate makes a new task's records as the user.
func mustCreate(t *testing.T, st *sqlite.Store, r task.NewRecords) task.NewRecords {
	t.Helper()
	if made, err := createRecords(st, asUser, r); err != nil || !made {
		t.Fatalf("CreateRecords %s = %v, made %v; want the task made", r.Name, err, made)
	}
	return r
}

func ids(r task.NewRecords) []worktree.ID {
	var out []worktree.ID
	for _, w := range r.Worktrees {
		out = append(out, w.ID)
	}
	return out
}

func TestEveryServiceRefusesWithoutACaller(t *testing.T) {
	st := testStore(t)
	p := mustCreate(t, st, planned("P", "", "backend"))
	folder := filepath.Join(t.TempDir(), "empty")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(t.TempDir(), "fresh")
	none := context.Background()
	for _, c := range []struct {
		name string
		call func() error
	}{
		{"CreateRecords of a new task", func() error { _, err := createRecords(st, none, planned("N", "", "backend")); return err }},
		{"CreateRecords joining a task", func() error { _, err := createRecords(st, none, planned("P", p.TaskID, "frontend")); return err }},
		{"DeleteRecords", func() error { return task.DeleteRecords(none, st.DB, p.TaskID, ids(p), true) }},
		{"DeleteRecords of no worktree", func() error { return task.DeleteRecords(none, st.DB, p.TaskID, nil, false) }},
		{"MakeFolder", func() error { _, err := task.MakeFolder(none, fresh); return err }},
		{"RemoveFolderIfEmpty", func() error { return task.RemoveFolderIfEmpty(none, p.TaskID, folder) }},
		{"RemoveFolder", func() error { return task.RemoveFolder(none, p.TaskID, folder, filepath.Dir(folder), nil) }},
		{"SetAboutIn", func() error { _, err := task.SetAboutIn(none, st.DB, p.TaskID, "x"); return err }},
		{"SetArchivedIn", func() error { return task.SetArchivedIn(none, st.DB, p.TaskID, true) }},
		{"SetAddedArchivedIn", func() error { return task.SetAddedArchivedIn(none, st.DB, p.TaskID, ids(p), true) }},
		{"MoveFolder", func() error { _, err := task.MoveFolder(none, check.Migrate, p.TaskID, folder, fresh); return err }},
		{"MoveRecords", func() error {
			return task.MoveRecords(none, st.DB, check.Migrate, p.TaskID, task.Move{Name: "Q", From: "/t/P", To: "/t/Q", Folder: "/t/Q"})
		}},
		{"RenameRecords", func() error {
			return task.RenameRecords(none, st.DB, p.TaskID, "Q", "Q", "/t/Q", map[worktree.ID]string{p.Worktrees[0].ID: "/t/Q/backend"})
		}},
	} {
		if err := c.call(); !errors.Is(err, check.ErrNoCaller) {
			t.Errorf("%s with no caller = %v, want ErrNoCaller", c.name, err)
		}
	}
	if n := count(t, st, "SELECT count(*) FROM task"); n != 1 {
		t.Errorf("%d tasks, want P alone", n)
	}
	if n := count(t, st, "SELECT count(*) FROM worktree WHERE archived = 0"); n != 1 {
		t.Errorf("%d unarchived worktrees, want P's one", n)
	}
	if n := count(t, st, "SELECT count(*) FROM task_member"); n != 1 {
		t.Errorf("%d member rows, want P's one", n)
	}
	if got, err := task.GetTask(st, p.TaskID); err != nil || got.About != "" {
		t.Errorf("P = %+v, %v; want no outcome line", got, err)
	}
	if !exists(folder) || exists(fresh) {
		t.Errorf("folders: the empty one kept %v, the fresh one made %v; want kept, not made", exists(folder), exists(fresh))
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// Each service checks its key as the caller in the context.
func TestTheServicesCheckTheirKeys(t *testing.T) {
	st := testStore(t)
	p := mustCreate(t, st, planned("P", "", "backend"))
	u := mustCreate(t, st, planned("U", "", "backend"))
	agent := agentOf(p.TaskID)
	folder := filepath.Join(t.TempDir(), "empty")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, want string
		call       func() error
	}{
		{"CreateRecords joining U", "agents can't add a repo to that task: it's outside their task and its sub tasks; ask the user",
			func() error { _, err := createRecords(st, agent, planned("U", u.TaskID, "frontend")); return err }},
		{"DeleteRecords of a worktree you added to P", "agents can't remove that worktree: their task's agents didn't add it; ask the user",
			func() error { return task.DeleteRecords(agent, st.DB, p.TaskID, ids(p), false) }},
		{"DeleteRecords of P itself", "agents can't remove a whole task, or its last worktree: it deletes the task its agents work in; ask the user",
			func() error { return task.DeleteRecords(agent, st.DB, p.TaskID, nil, true) }},
		{"RemoveFolderIfEmpty of P's", "agents can't remove a whole task, or its last worktree: it deletes the task its agents work in; ask the user",
			func() error { return task.RemoveFolderIfEmpty(agent, p.TaskID, folder) }},
		{"RemoveFolder of P's", "agents can't remove a whole task, or its last worktree: it deletes the task its agents work in; ask the user",
			func() error { return task.RemoveFolder(agent, p.TaskID, folder, filepath.Dir(folder), nil) }},
		{"SetAboutIn U", "agents can't set another task's outcome line: it belongs to that task's agents; ask the user",
			func() error { _, err := task.SetAboutIn(agent, st.DB, u.TaskID, "x"); return err }},
		{"SetArchivedIn P", "agents can't archive a task: it stops every agent in the task; ask the user",
			func() error { return task.SetArchivedIn(agent, st.DB, p.TaskID, true) }},
		{"MoveFolder of P's to migrate it", "agents can't migrate tasks: it moves every task's folders; ask the user",
			func() error {
				_, err := task.MoveFolder(agent, check.Migrate, p.TaskID, folder, folder+"-moved")
				return err
			}},
		{"MoveRecords of P to rename it", "agents can't rename a task: it moves the task's folder, branches and session under its agents; ask the user",
			func() error {
				return task.MoveRecords(agent, st.DB, check.Rename, p.TaskID, task.Move{Name: "Q", From: "/t/P", To: "/t/Q", Folder: "/t/Q"})
			}},
		{"RenameRecords of P", "agents can't rename a task: it moves the task's folder, branches and session under its agents; ask the user",
			func() error {
				return task.RenameRecords(agent, st.DB, p.TaskID, "Q", "Q", "/t/Q", map[worktree.ID]string{p.Worktrees[0].ID: "/t/Q/backend"})
			}},
	} {
		if err := c.call(); err == nil || err.Error() != c.want {
			t.Errorf("%s as P's agent = %v, want %q", c.name, err, c.want)
		}
	}
	if n := count(t, st, "SELECT count(*) FROM task_member"); n != 2 || !exists(folder) {
		t.Errorf("a refused service changed something: %d member rows, the folder kept %v", n, exists(folder))
	}
	if n := count(t, st, "SELECT count(*) FROM task WHERE name = 'P' AND folder = '/t/P'"); n != 1 {
		t.Error("a refused MoveRecords or RenameRecords moved P")
	}
}

// MoveFolder renames a folder to its new place, making the folders above
// it; never over what is there, and never by copying. A folder not there
// is nothing to move.
func TestMoveFolder(t *testing.T) {
	root := t.TempDir()
	from, to := filepath.Join(root, "old", "feat"), filepath.Join(root, "tasks", "feat", "backend")
	if err := os.MkdirAll(filepath.Join(from, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	id := newTaskID()
	if moved, err := task.MoveFolder(asUser, check.Migrate, id, from, to); err != nil || !moved {
		t.Fatalf("MoveFolder = %v, moved %v; want moved", err, moved)
	}
	if exists(from) || !exists(filepath.Join(to, "src")) {
		t.Errorf("after the move: %s there %v, %s/src there %v", from, exists(from), to, exists(filepath.Join(to, "src")))
	}
	if moved, err := task.MoveFolder(asUser, check.Migrate, id, from, to); err != nil || moved {
		t.Errorf("MoveFolder of a folder not there = %v, moved %v; want nothing moved", err, moved)
	}
	if err := os.MkdirAll(from, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := task.MoveFolder(asUser, check.Migrate, id, from, to)
	if want := to + " already exists; wisp won't move " + from + " over it"; errs.CodeOf(err) != errs.Conflict || err.Error() != want {
		t.Errorf("MoveFolder over a folder = %v, want the conflict %q", err, want)
	}
	if !exists(filepath.Join(to, "src")) {
		t.Error("MoveFolder over a folder changed it")
	}
}

// MoveRecords moves a task's records to its new place in tx: each
// worktree's path, and the task's name and folder.
func TestMoveRecordsMovesPathsNameAndFolder(t *testing.T) {
	st := testStore(t)
	p := mustCreate(t, st, planned("P", "", "backend", "frontend"))
	u := mustCreate(t, st, planned("U", "", "backend"))
	m := task.Move{Name: "Q", From: "/t/P", To: "/n/Q", Folder: "/n/Q"}
	if err := task.MoveRecords(asUser, st.DB, check.Migrate, p.TaskID, m); err != nil {
		t.Fatal(err)
	}
	got, err := task.MembersIn(st.DB, p.TaskID)
	if err != nil || len(got) != 2 {
		t.Fatalf("P's members = %+v, %v", got, err)
	}
	for _, w := range got {
		if w.Path != "/n/Q/"+w.RepoName || w.Name != "P" || w.TaskName != "Q" || w.Folder != "/n/Q" || !w.InTask {
			t.Errorf("%s after the move = %+v", w.RepoName, w)
		}
	}
	if others, _ := task.MembersIn(st.DB, u.TaskID); others[0].Path != "/t/U/backend" || others[0].TaskName != "U" {
		t.Errorf("U moved too: %+v", others[0])
	}
}

func TestCreateRecordsMakesANewTaskWithThePlannedIDs(t *testing.T) {
	st := testStore(t)
	p := mustCreate(t, st, planned("P", "", "backend"))
	c := planned("C", "", "backend", "frontend")
	c.Parent = p.TaskID

	made, err := createRecords(st, agentOf(p.TaskID, c.TaskID), c)
	if err != nil || !made {
		t.Fatalf("CreateRecords C = %v, made %v; want the task made", err, made)
	}
	got, err := task.FindTask(st, "C")
	if err != nil || got.ID != c.TaskID || got.ParentID != p.TaskID || got.Folder != "/t/C" {
		t.Fatalf("C = %+v, %v; want id %s, parent P, folder /t/C", got, err, c.TaskID)
	}
	ms, err := task.Members(st, c.TaskID)
	if err != nil || len(ms) != 2 {
		t.Fatalf("C's members = %+v, %v; want backend and frontend", ms, err)
	}
	wantBy := worktree.AddedBy{Kind: actor.Agent, TaskID: string(p.TaskID), Pane: "qid::pane:p", AgentID: "qid::agent:a"}
	for i, m := range ms {
		if m.ID != c.Worktrees[i].ID || m.AddedBy != wantBy {
			t.Errorf("C's %s = id %s, added by %+v; want the planned id %s, added by P's agent", m.RepoName, m.ID, m.AddedBy, c.Worktrees[i].ID)
		}
	}
}

func TestCreateRecordsJoinsTheCheckedTask(t *testing.T) {
	st := testStore(t)
	p := mustCreate(t, st, planned("P", "", "backend"))
	j := planned("P", p.TaskID, "frontend")

	made, err := createRecords(st, agentOf(p.TaskID), j)
	if err != nil || made {
		t.Fatalf("CreateRecords joining P = %v, made %v; want P joined, not made", err, made)
	}
	if ms, err := task.Members(st, p.TaskID); err != nil || len(ms) != 2 {
		t.Errorf("P's members = %+v, %v; want backend and frontend", ms, err)
	}
	if n := count(t, st, "SELECT count(*) FROM task"); n != 1 {
		t.Errorf("%d tasks, want P alone", n)
	}
}

// A task of the add's name made, or removed and made again, after the add
// was planned isn't the one its run locked: the add is refused, whoever
// asked, and writes nothing. So is a worktree whose name is taken.
func TestCreateRecordsRefusesATaskMadeMeanwhile(t *testing.T) {
	st := testStore(t)
	p := mustCreate(t, st, planned("P", "", "backend"))
	const changed = "task 'P' isn't the one wisp checked: it was made or replaced meanwhile; run wisp add again"
	for _, c := range []struct {
		name string
		ctx  context.Context
		r    task.NewRecords
		want string
	}{
		{"an agent's, planned as a new task", agentOf(p.TaskID), planned("P", "", "frontend"), changed},
		{"yours, planned as a new task", asUser, planned("P", "", "frontend"), changed},
		{"planned to join a task that's gone", asUser, planned("P", newTaskID(), "frontend"), changed},
		{"planned to join a task that's gone, of a name no task has", asUser, planned("Q", newTaskID(), "frontend"),
			"task 'Q' isn't the one wisp checked: it was made or replaced meanwhile; run wisp add again"},
		{"a worktree whose name is taken", asUser, planned("P", p.TaskID, "backend"), "worktree 'backend/P' already exists"},
	} {
		_, err := createRecords(st, c.ctx, c.r)
		if err == nil || err.Error() != c.want || errs.CodeOf(err) != errs.Conflict {
			t.Errorf("%s: CreateRecords = %v (%s), want a conflict: %q", c.name, err, errs.CodeOf(err), c.want)
		}
	}
	if n := count(t, st, "SELECT count(*) FROM task"); n != 1 {
		t.Errorf("%d tasks, want P alone", n)
	}
	if n := count(t, st, "SELECT count(*) FROM worktree"); n != 1 {
		t.Errorf("%d worktrees, want P's backend alone", n)
	}
}

func TestDeleteRecordsUndoesCreateRecords(t *testing.T) {
	st := testStore(t)
	n := mustCreate(t, st, planned("N", "", "backend", "frontend"))
	for range 2 { // undone already is done
		if err := task.DeleteRecords(asUser, st.DB, n.TaskID, ids(n), true); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"task", "worktree", "task_member"} {
		if c := count(t, st, "SELECT count(*) FROM "+table); c != 0 {
			t.Errorf("%d %s rows, want none", c, table)
		}
	}
}

// Undoing a join takes only the worktrees it added: the task and its
// other worktree stay. An agent may undo its own join to its own task.
func TestDeleteRecordsOfAJoinKeepsTheTask(t *testing.T) {
	st := testStore(t)
	p := mustCreate(t, st, planned("P", "", "backend"))
	j := planned("P", p.TaskID, "frontend")
	agent := agentOf(p.TaskID)
	if _, err := createRecords(st, agent, j); err != nil {
		t.Fatal(err)
	}
	if err := task.DeleteRecords(agent, st.DB, p.TaskID, ids(j), false); err != nil {
		t.Fatalf("the agent's undo of its join = %v", err)
	}
	if ms, err := task.Members(st, p.TaskID); err != nil || len(ms) != 1 || ms[0].RepoName != "backend" {
		t.Errorf("P's members = %+v, %v; want backend alone", ms, err)
	}
	// A task that has another worktree isn't deleted with what an add made.
	if err := task.DeleteRecords(asUser, st.DB, p.TaskID, nil, true); errs.CodeOf(err) != errs.Conflict {
		t.Errorf("DeleteRecords of P, which has backend = %v, want a conflict", err)
	}
	if n := count(t, st, "SELECT count(*) FROM task"); n != 1 {
		t.Errorf("%d tasks, want P kept", n)
	}
}

func TestMakeFolderAndRemoveFolderIfEmpty(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tasks", "N")
	for _, want := range []bool{true, false} {
		if made, err := task.MakeFolder(asUser, dir); err != nil || made != want {
			t.Fatalf("MakeFolder = %v, made %v; want made %v", err, made, want)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "BRIEF.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := newTaskID()
	if err := task.RemoveFolderIfEmpty(asUser, id, dir); err != nil || !exists(dir) {
		t.Errorf("RemoveFolderIfEmpty of a folder with a file = %v, kept %v; want nil, kept", err, exists(dir))
	}
	if err := os.Remove(filepath.Join(dir, "BRIEF.md")); err != nil {
		t.Fatal(err)
	}
	for range 2 { // gone already is done
		if err := task.RemoveFolderIfEmpty(asUser, id, dir); err != nil || exists(dir) {
			t.Errorf("RemoveFolderIfEmpty of an empty folder = %v, kept %v; want nil, gone", err, exists(dir))
		}
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := task.MakeFolder(asUser, file); errs.CodeOf(err) != errs.Conflict {
		t.Errorf("MakeFolder over a file = %v, want a conflict", err)
	}
}

// Removing a task's last worktree deletes its folder, but never a
// worktree in it that wisp didn't put there, nor another record's.
func TestRemoveFolderKeepsWorktreesThatArentItsOwn(t *testing.T) {
	id := newTaskID()
	folder := t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(folder, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(folder, "backend"), 0o755); err != nil { // emptied by the trash
		t.Fatal(err)
	}
	stray := filepath.Join(folder, "feat")
	write(filepath.Join(stray, ".git"), "gitdir: /elsewhere\n")
	write(filepath.Join(stray, "work.txt"), "unsaved")

	if err := task.RemoveFolder(asUser, id, folder, filepath.Dir(folder), nil); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(stray, "work.txt")) {
		t.Fatal("deleted another worktree in the task folder")
	}
	if exists(filepath.Join(folder, ".claude")) || exists(filepath.Join(folder, "backend")) {
		t.Error("left the task's own .claude link or an empty folder")
	}

	// Another record's worktree in it, though not a checkout now, stays too.
	recorded := t.TempDir()
	write(filepath.Join(recorded, "other", "notes.md"), "its notes")
	if err := task.RemoveFolder(asUser, id, recorded, filepath.Dir(recorded), []string{"/elsewhere", filepath.Join(recorded, "other")}); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(recorded, "other", "notes.md")) {
		t.Error("deleted another record's worktree")
	}

	plain := t.TempDir()
	write(filepath.Join(plain, "notes.md"), "an agent's notes")
	for range 2 { // gone already is done
		if err := task.RemoveFolder(asUser, id, plain, filepath.Dir(plain), []string{"/elsewhere"}); err != nil {
			t.Fatal(err)
		}
	}
	if exists(plain) {
		t.Error("a task folder holding no worktree stays")
	}
}

// wisp deletes only inside the tasks folder (or the old root): a task
// folder anywhere else, or the root itself, is left where it is.
func TestRemoveFolderLeavesAFolderOutsideItsRoot(t *testing.T) {
	id := newTaskID()
	tasks := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "P")
	for _, folder := range []string{elsewhere, tasks} {
		if err := os.MkdirAll(filepath.Join(folder, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "notes.md"), []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := task.RemoveFolder(asUser, id, folder, tasks, nil); err != nil {
			t.Errorf("RemoveFolder(%s) = %v, want nil", folder, err)
		}
		if !exists(filepath.Join(folder, "notes.md")) || !exists(filepath.Join(folder, ".claude")) {
			t.Errorf("RemoveFolder deleted in %s, outside %s", folder, tasks)
		}
	}
}

func TestSetAboutInGivesTheOldLine(t *testing.T) {
	st := testStore(t)
	p := mustCreate(t, st, planned("P", "", "backend"))
	for _, c := range []struct{ set, old string }{{"first", ""}, {"second", "first"}, {"", "second"}} {
		old, err := task.SetAboutIn(asUser, st.DB, p.TaskID, c.set)
		if err != nil || old != c.old {
			t.Errorf("SetAboutIn(%q) = %q, %v; want %q", c.set, old, err, c.old)
		}
	}
	if _, err := task.SetAboutIn(asUser, st.DB, newTaskID(), "x"); errs.CodeOf(err) != errs.NotFound {
		t.Errorf("SetAboutIn of no task = %v, want not found", err)
	}
}

// RestoreAboutIn sets the line back only while the task still has the
// line it replaced: a newer one is yours, and stays.
func TestRestoreAboutInKeepsANewerLine(t *testing.T) {
	st := testStore(t)
	p := mustCreate(t, st, planned("P", "", "backend"))
	if _, err := task.SetAboutIn(asUser, st.DB, p.TaskID, "the add's"); err != nil {
		t.Fatal(err)
	}
	if ok, err := task.RestoreAboutIn(asUser, st.DB, p.TaskID, "the add's", "before"); err != nil || !ok {
		t.Errorf("RestoreAboutIn of the add's line = %v, %v; want restored", ok, err)
	}
	if _, err := task.SetAboutIn(asUser, st.DB, p.TaskID, "yours"); err != nil {
		t.Fatal(err)
	}
	if ok, err := task.RestoreAboutIn(asUser, st.DB, p.TaskID, "the add's", "before"); err != nil || ok {
		t.Errorf("RestoreAboutIn over a newer line = %v, %v; want not restored", ok, err)
	}
	if old, _ := task.SetAboutIn(asUser, st.DB, p.TaskID, ""); old != "yours" {
		t.Errorf("the line is %q, want yours kept", old)
	}
}

func TestSetArchivedInSetsEveryMemberAndNoOther(t *testing.T) {
	st := testStore(t)
	p := mustCreate(t, st, planned("P", "", "backend", "frontend"))
	mustCreate(t, st, planned("U", "", "backend"))
	// archived is the archived worktrees' paths, in order.
	archived := func() string {
		t.Helper()
		var paths string
		if err := st.DB.QueryRow(`SELECT COALESCE(group_concat(path, ' '), '') FROM (SELECT path FROM worktree WHERE archived = 1 ORDER BY path)`).Scan(&paths); err != nil {
			t.Fatal(err)
		}
		return paths
	}
	if err := task.SetArchivedIn(asUser, st.DB, p.TaskID, true); err != nil || archived() != "/t/P/backend /t/P/frontend" {
		t.Errorf("SetArchivedIn(P, true) = %v, archived %q; want P's two and not U's", err, archived())
	}
	if err := task.SetArchivedIn(asUser, st.DB, p.TaskID, false); err != nil || archived() != "" {
		t.Errorf("SetArchivedIn(P, false) = %v, archived %q; want none", err, archived())
	}
}

// An agent's add to its own stopped, archived task archives what it added,
// though the agent may not archive the task: SetAddedArchivedIn checks
// task/add-repo, and changes only worktrees of that task its task added.
func TestSetAddedArchivedInChangesOnlyWhatTheAddAdded(t *testing.T) {
	st := testStore(t)
	p := mustCreate(t, st, planned("P", "", "backend"))
	u := mustCreate(t, st, planned("U", "", "backend"))
	agent := agentOf(p.TaskID)
	join := planned("P", p.TaskID, "frontend")
	if _, err := createRecords(st, agent, join); err != nil {
		t.Fatal(err)
	}
	archived := func() int { return count(t, st, "SELECT count(*) FROM worktree WHERE archived = 1") }

	for _, c := range []struct {
		name, want string
		ctx        context.Context
		ids        []worktree.ID
	}{
		{"P's worktree the user added", "worktree backend/P wasn't added by this add's task", agent, ids(p)},
		{"U's worktree", "worktree backend/U isn't in task " + p.TaskID.DisplayID(), agent, ids(u)},
		{"as U's agent", "agents can't add a repo to that task: it's outside their task and its sub tasks; ask the user",
			agentOf(u.TaskID), ids(join)},
	} {
		if err := task.SetAddedArchivedIn(c.ctx, st.DB, p.TaskID, c.ids, true); err == nil || err.Error() != c.want {
			t.Errorf("%s: SetAddedArchivedIn = %v, want %q", c.name, err, c.want)
		}
	}
	if archived() != 0 {
		t.Fatalf("%d archived after refusals, want none", archived())
	}
	if err := task.SetAddedArchivedIn(agent, st.DB, p.TaskID, ids(join), true); err != nil || archived() != 1 {
		t.Errorf("SetAddedArchivedIn(frontend, true) = %v, %d archived; want frontend alone", err, archived())
	}
	if n := count(t, st, "SELECT count(*) FROM worktree WHERE archived = 1 AND id = ?", string(join.Worktrees[0].ID)); n != 1 {
		t.Error("frontend isn't the one archived")
	}
	if err := task.SetAddedArchivedIn(agent, st.DB, p.TaskID, ids(join), false); err != nil || archived() != 0 {
		t.Errorf("SetAddedArchivedIn(frontend, false) = %v, %d archived; want none", err, archived())
	}
}

// RenameRecords renames a task's own records in tx: each worktree's name,
// and its path as moves gives it, and the task's name and folder. An
// agent may rename a sub task in its scope; another task is left as it
// was.
func TestRenameRecordsRenamesWorktreesAndTheTask(t *testing.T) {
	st := testStore(t)
	p := mustCreate(t, st, planned("P", "", "backend"))
	c := mustCreate(t, st, planned("C", "", "backend", "frontend"))
	moves := map[worktree.ID]string{}
	for _, w := range c.Worktrees {
		moves[w.ID] = "/t/D/" + w.RepoName
	}
	if err := task.RenameRecords(agentOf(p.TaskID, c.TaskID), st.DB, c.TaskID, "D", "D", "/t/D", moves); err != nil {
		t.Fatal(err)
	}
	got, err := task.MembersIn(st.DB, c.TaskID)
	if err != nil || len(got) != 2 {
		t.Fatalf("C's members = %+v, %v", got, err)
	}
	for _, w := range got {
		if w.Path != "/t/D/"+w.RepoName || w.Name != "D" || w.TaskName != "D" || w.Folder != "/t/D" {
			t.Errorf("%s after the rename = %+v", w.RepoName, w)
		}
	}
	if others, _ := task.MembersIn(st.DB, p.TaskID); others[0].Path != "/t/P/backend" || others[0].Name != "P" || others[0].TaskName != "P" {
		t.Errorf("P was renamed too: %+v", others[0])
	}
}

// MoveFolder's refusal to move to another disk is a conflict that says
// only what's wrong: each caller says what to do about it.
func TestOtherDiskError(t *testing.T) {
	var err error = &task.OtherDiskError{From: "/a/feat", Dir: "/b"}
	if want := "/a/feat and /b are on different disks, and wisp moves a folder only by renaming it"; err.Error() != want {
		t.Errorf("the error is %q, want %q", err, want)
	}
	if errs.CodeOf(err) != errs.Conflict {
		t.Errorf("its code is %s, want conflict", errs.CodeOf(err))
	}
}
