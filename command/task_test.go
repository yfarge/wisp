package command

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
)

func taskMembers() []*task.Worktree {
	b := &task.Worktree{Name: "ENG-1", RepoName: "backend", Repo: "github.com/acme/backend", Path: "/wt/ENG-1/backend", Folder: "/wt/ENG-1", TaskName: "ENG-1", InTask: true}
	f := &task.Worktree{Name: "ENG-1", RepoName: "frontend", Repo: "github.com/acme/frontend", Path: "/wt/ENG-1/frontend", Folder: "/wt/ENG-1", TaskName: "ENG-1", InTask: true}
	return []*task.Worktree{b, f}
}

func TestATaskHasOneAgentWindowAndEachRepos(t *testing.T) {
	cfg := &config.Config{
		Windows: []config.Window{
			{Name: "editor", Command: "nvim ."},
			{Name: "claude", Command: "claude --permission-mode=auto"},
			{Name: "server", Command: "pnpm dev", WaitForSetup: true},
		},
		Restore: config.Restore{Allow: []string{"claude", "omp"}},
	}
	hasSetup := func(w *task.Worktree) bool { return w.RepoName == "backend" }
	got := taskWindows(cfg, taskMembers(), "/bin/ws", hasSetup)
	want := []winSpec{
		{"claude", "/wt/ENG-1", "claude --permission-mode=auto", true},
		{"backend:editor", "/wt/ENG-1/backend", "nvim .", false},
		{"backend:server", "/wt/ENG-1/backend", "'/bin/ws' setup --wait 'ENG-1/backend' && pnpm dev", false},
		{"frontend:editor", "/wt/ENG-1/frontend", "nvim .", false},
		{"frontend:server", "/wt/ENG-1/frontend", "pnpm dev", false},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

// A task's repo sets up in repo:setup; a record from the old layout, whose
// session may still be running, keeps its setup window.
func TestSetupWindowNames(t *testing.T) {
	m := taskMembers()
	lone := &task.Worktree{Name: "x", RepoName: "backend"}
	if setupWindowName(lone) != "setup" || setupWindowName(m[0]) != "backend:setup" {
		t.Errorf("names: %q %q", setupWindowName(lone), setupWindowName(m[0]))
	}
	for name, want := range map[string]bool{"setup": true, "backend:setup": true, "server": false, "backend:server": false} {
		if isSetupWindow(name) != want {
			t.Errorf("isSetupWindow(%q) = %v", name, !want)
		}
	}
}

func TestWindowsOfARepoInATask(t *testing.T) {
	m := taskMembers()
	member, base := windowOwner("frontend:server", m)
	if member != m[1] || base != "server" {
		t.Errorf("frontend:server → %v, %q", member, base)
	}
	member, base = windowOwner("claude", m)
	if member != nil || base != "claude" {
		t.Errorf("claude → %v, %q", member, base)
	}
}

func TestFindRepoTriesHereThenBesideItThenRecords(t *testing.T) {
	isRepo := func(p string) bool { return p == "/code/backend" || p == "/code/frontend" || p == "/other/tools" }
	known := map[string]string{"tools": "/other/tools"}
	cases := map[string]string{"backend": "/code/backend", "frontend": "/code/frontend", "tools": "/other/tools"}
	for name, want := range cases {
		if got, err := findRepo(name, "/code/backend", nil, known, isRepo); err != nil || got != want {
			t.Errorf("findRepo(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := findRepo("cdk", "/code/backend", nil, known, isRepo); err == nil {
		t.Error("found a repo that isn't anywhere")
	}
	if got, _ := findRepo("tools", "", nil, known, isRepo); got != "/other/tools" {
		t.Errorf("outside a repo: %q", got)
	}
}

func TestFindRepoBesideATaskMembersMainCheckout(t *testing.T) {
	isRepo := func(p string) bool { return p == "/src/frontend" }
	got, err := findRepo("frontend", "", []string{"/src/backend"}, nil, isRepo)
	if err != nil || got != "/src/frontend" {
		t.Errorf("findRepo = %q, %v; want /src/frontend", got, err)
	}
}

func TestFindRepoSaysWhereItLooked(t *testing.T) {
	isRepo := func(string) bool { return false }
	_, err := findRepo("frontend", "/code/backend", []string{"/code/backend", "/more/api"}, nil, isRepo)
	want := "can't find the frontend repo: looked beside /code, /more"
	if err == nil || err.Error() != want {
		t.Errorf("error = %v; want %q", err, want)
	}
}

// A wait_for_setup window waits for setup only when the repo has setup,
// and a window with no command stays a plain shell.
func TestARepoWindowWaitsForSetupOnlyWhenThereIsSetup(t *testing.T) {
	cfg := &config.Config{
		Windows: []config.Window{
			{Name: "server", Command: "pnpm dev", WaitForSetup: true},
			{Name: "shell", WaitForSetup: true},
		},
	}
	w := taskMembers()[0]

	got := repoWindows(cfg, w, "/bin/ws", true)
	want := []winSpec{
		{"backend:server", w.Path, "'/bin/ws' setup --wait 'ENG-1/backend' && pnpm dev", false},
		{"backend:shell", w.Path, "", false},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("with setup: got %v\nwant %v", got, want)
	}
	if plain := repoWindows(cfg, w, "/bin/ws", false); plain[0].cmd != "pnpm dev" {
		t.Errorf("with no setup configured, server window = %q, want pnpm dev", plain[0].cmd)
	}
}

// openSandboxWindows opens windows in a new session on the sandbox's
// tmux server.
func openSandboxWindows(t *testing.T, s *sandbox, session string, id task.ID, env map[string]string, specs []winSpec) {
	t.Helper()
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	if err := openWindows(session, id, env, specs); err != nil {
		t.Fatal(err)
	}
}

func TestOpenWindowsSetsTheSessionEnvironment(t *testing.T) {
	s := newSandbox(t, "")
	dir := t.TempDir()
	openSandboxWindows(t, s, "feat", "", map[string]string{"WISP_NUMBER": "3"}, []winSpec{{"a", dir, "", false}, {"b", dir, "", false}})
	if got := s.tmux("show-environment", "-t", "=feat", "WISP_NUMBER"); got != "WISP_NUMBER=3" {
		t.Errorf("session environment = %q, want WISP_NUMBER=3", got)
	}
}

// An agent's hook reads @ws_session as soon as the agent starts, so the
// session has it before any window's command runs.
func TestOpenWindowsTagsTheSessionBeforeCommandsRun(t *testing.T) {
	s := newSandbox(t, "")
	dir := t.TempDir()
	out := filepath.Join(dir, "seen")
	read := fmt.Sprintf("tmux -L %s show-options -v -t =feat: @ws_session > %s", s.sock, out)
	openSandboxWindows(t, s, "feat", "abcd2345", nil, []winSpec{{"a", dir, read, false}})
	s.waitFor("the window's command to run", func() bool {
		got, _ := os.ReadFile(out)
		return len(got) > 0
	})
	if got, _ := os.ReadFile(out); strings.TrimSpace(string(got)) != "abcd2345" {
		t.Errorf("the window's command saw @ws_session = %q", got)
	}
}

// With base-index 1 in tmux.conf there is no window 0; a session still
// gets its windows named, its commands run and its first window current.
func TestOpenWindowsWorksWithAnyBaseIndex(t *testing.T) {
	s := newSandbox(t, "")
	s.tmux("set-option", "-g", "base-index", "1")
	dir := t.TempDir()
	mark := filepath.Join(dir, "ran")
	openSandboxWindows(t, s, "feat", "", nil, []winSpec{{"a", dir, "touch " + mark, false}, {"backend:b", dir, "", false}})
	if got := s.tmux("list-windows", "-t", "=feat:", "-F", "#{window_name} #{window_active}"); got != "a 1\nbackend:b 0" {
		t.Errorf("windows and which is current = %q, want a (current) and backend:b", got)
	}
	s.waitFor("the first window's command to run", func() bool { return exists(mark) })
}

// A task's repos share its one session, made with its first worktree and
// named after the task.
func TestAddingASecondRepoKeepsTheTasksOneSession(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	members := taskMembers()
	for _, w := range members {
		if err := recordAdd(st, w, w.Folder, actor.Actor{Kind: actor.User}, ""); err != nil {
			t.Fatalf("adding %s: %v", w.RepoName, err)
		}
	}
	all, err := session.All(st)
	if err != nil || len(all) != 1 {
		t.Fatalf("sessions = %+v (%v), want one", all, err)
	}
	if s := all[0]; s.ID != members[0].TaskID.Qid() || s.Key != members[0].TaskID.Qid() || s.Name != "ENG-1" || members[1].TaskID.Qid() != s.ID {
		t.Errorf("session = %+v, want the task's %s, named ENG-1", s, members[0].TaskID)
	}
}

// countRows counts the rows a query matches.
func countRows(t *testing.T, st *sqlite.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRecordAddWritesTheWorktreeItsMemberAndTheTask(t *testing.T) {
	st := openTestStore(t)
	w := &task.Worktree{Name: "ENG-1", Repo: "github.com/acme/backend", RepoName: "backend", Path: "/wt/ENG-1/backend", CreatedAt: time.Now().UTC()}
	if err := recordAdd(st, w, "/wt/ENG-1", actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := qid.ParseOf[qid.Worktree](string(w.ID)); err != nil || w.TaskName != "ENG-1" || w.Folder != "/wt/ENG-1" || !w.InTask {
		t.Errorf("filled in: %+v, want a worktree qid, task ENG-1 at /wt/ENG-1, in a task", w)
	}
	if n := countRows(t, st, "SELECT COUNT(*) FROM task_member"); n != 1 {
		t.Errorf("%d task_member rows, want 1", n)
	}
	if n := countRows(t, st, "SELECT COUNT(*) FROM task_member WHERE worktree_id = ? AND task_id = ?", w.ID, w.TaskID); n != 1 {
		t.Errorf("no task_member row (%s, %s)", w.ID, w.TaskID)
	}
	if tk, err := task.GetTask(st, w.TaskID); err != nil || tk.Name != "ENG-1" || tk.Folder != "/wt/ENG-1" {
		t.Errorf("task = %+v, %v; want ENG-1 at /wt/ENG-1", tk, err)
	}
}

// recordAdd records w in the task named by its name, with folder as the
// task's folder, as wisp add's records step does, in one transaction:
// task.CreateRecords as by, with by's scope, and the new task's session.
// checked is the task by was allowed to add to, "" for a new task; for
// you, "" joins the task of that name when there is one, as wisp add finds
// it. It fills in w.ID, TaskID, TaskName, Folder, InTask and AddedBy.
func recordAdd(st *sqlite.Store, w *task.Worktree, folder string, by actor.Actor, checked task.ID) error {
	if checked == "" && by.Kind == actor.User {
		t, err := findTask(st, w.Name)
		if err != nil {
			return err
		}
		if t != nil {
			checked = t.ID
		}
	}
	r := task.NewRecords{TaskID: checked, Name: w.Name, Folder: folder, CreatedAt: w.CreatedAt, Checked: checked}
	if r.TaskID == "" {
		r.TaskID = qid.NewOf[qid.Task](w.CreatedAt)
	}
	if by.Kind == actor.Agent {
		r.Parent = task.ID(by.TaskID)
		if by.TaskID != "" {
			scope, err := subtasks.Scope(st.DB, task.ID(by.TaskID))
			if err != nil {
				return err
			}
			by.Scope = scope
		}
	}
	w.ID = worktree.NewID(w.CreatedAt)
	row := w.WorktreeRow()
	r.Worktrees = []worktree.Worktree{row}
	ctx := actor.With(context.Background(), by)
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	made, err := task.CreateRecords(ctx, tx, r)
	if err != nil {
		return err
	}
	if made {
		if err := session.CreateRecord(ctx, tx, r.TaskID.Qid(), w.Name); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	w.TaskID, w.TaskName, w.Folder, w.InTask = r.TaskID, w.Name, folder, true
	w.AddedBy = worktree.AddedBy{Kind: by.Kind}
	if by.Kind == actor.Agent {
		w.AddedBy = worktree.AddedBy{Kind: by.Kind, TaskID: by.TaskID, Pane: by.Pane}
	}
	return nil
}

func TestSetTaskArchivedSetsEveryMemberAndNoOther(t *testing.T) {
	st := openTestStore(t)
	a := addTaskWorktree(t, st, "backend", "ENG-1")
	b := &task.Worktree{Name: "ENG-1", Repo: "github.com/acme/frontend", RepoName: "frontend", Path: filepath.Join(a.Folder, "frontend")}
	if err := recordAdd(st, b, a.Folder, actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Fatal(err)
	}
	other := addTaskWorktree(t, st, "backend", "ENG-2")
	archived := func() string {
		t.Helper()
		all, err := task.List(st)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, w := range all {
			if w.Archived {
				out = append(out, w.Address())
			}
		}
		return strings.Join(out, " ")
	}

	if err := setTaskArchived(st, a.TaskID, true); err != nil {
		t.Fatal(err)
	}
	if got := archived(); got != "ENG-1/backend ENG-1/frontend" {
		t.Errorf("archived: %q, want both of ENG-1's worktrees and not %s", got, other.Address())
	}
	if err := setTaskArchived(st, a.TaskID, false); err != nil {
		t.Fatal(err)
	}
	if got := archived(); got != "" {
		t.Errorf("archived after bringing it back: %q, want none", got)
	}
}

// addedByOf is a worktree's added_by as stored, "" when NULL.
func addedByOf(t *testing.T, st *sqlite.Store, w *task.Worktree) string {
	t.Helper()
	var by sql.NullString
	if err := st.DB.QueryRow(`SELECT added_by FROM worktree WHERE id = ?`, w.ID).Scan(&by); err != nil {
		t.Fatal(err)
	}
	return by.String
}

func TestAnAgentsNewTaskIsItsSubTask(t *testing.T) {
	st := openTestStore(t)
	p := addTaskWorktree(t, st, "backend", "P")
	c := addTaskWorktreeBy(t, st, "backend", "C", agentOf(p))
	if got := parentOf(t, st, c.TaskID); got != string(p.TaskID) {
		t.Errorf("C's parent = %q, want P's, %q", got, p.TaskID)
	}
	if got, want := addedByOf(t, st, c), `{"kind":"agent","task_id":"`+string(p.TaskID)+`"}`; got != want {
		t.Errorf("C's worktree's added_by = %s, want %s", got, want)
	}
	if c.AddedBy != (worktree.AddedBy{Kind: actor.Agent, TaskID: string(p.TaskID)}) {
		t.Errorf("C's worktree's AddedBy = %+v, want P's agent's", c.AddedBy)
	}
}

// Your wisp add, typed in a task's pane, makes a top-level task.
func TestYourNewTaskHasNoParent(t *testing.T) {
	st := openTestStore(t)
	p := addTaskWorktree(t, st, "backend", "P")
	you := actor.Actor{Kind: actor.User, Task: "P", TaskID: string(p.TaskID), Pane: fakePane(1)}
	c := addTaskWorktreeBy(t, st, "backend", "C", you)
	if got := parentOf(t, st, c.TaskID); got != "" {
		t.Errorf("C's parent = %q, want none", got)
	}
	if got, want := addedByOf(t, st, c), `{"kind":"user"}`; got != want {
		t.Errorf("C's worktree's added_by = %s, want %s", got, want)
	}
}

// Adding a repo to a task never changes its parent, whoever adds it. An
// agent of another task is refused: the records check the policy.
func TestAddingARepoKeepsTheTasksParent(t *testing.T) {
	st := openTestStore(t)
	p := addTaskWorktree(t, st, "backend", "P")
	q := addTaskWorktree(t, st, "backend", "Q")
	c := addTaskWorktreeBy(t, st, "backend", "C", agentOf(p))
	for _, c2 := range []struct {
		repo    string
		by      actor.Actor
		refused bool
	}{
		{"frontend", actor.Actor{Kind: actor.User}, false},
		{"api", agentOf(c), false},
		{"web", agentOf(q), true},
	} {
		w := &task.Worktree{Name: "C", Repo: "github.com/acme/" + c2.repo, RepoName: c2.repo, Path: filepath.Join(c.Folder, c2.repo)}
		err := recordAdd(st, w, c.Folder, c2.by, c.TaskID)
		switch {
		case c2.refused && errs.CodeOf(err) != errs.RefusedForAgent:
			t.Errorf("add C --repos %s by %+v: %v, want it refused", c2.repo, c2.by, err)
		case c2.refused:
		case err != nil:
			t.Fatal(err)
		case w.TaskID != c.TaskID:
			t.Fatalf("add C --repos %s made task %s, want C's, %s", c2.repo, w.TaskID, c.TaskID)
		}
		if got := parentOf(t, st, c.TaskID); got != string(p.TaskID) {
			t.Errorf("after add C --repos %s by %+v: C's parent = %q, want P's, %q", c2.repo, c2.by, got, p.TaskID)
		}
	}
}

// A worktree goes only into the task wisp checked (Decision 30): a task
// of that name made, or removed and made again, after the check refuses
// it, whoever adds it. Adds that checked the task of that name join it.
func TestAnAddGoesOnlyIntoTheCheckedTask(t *testing.T) {
	st := openTestStore(t)
	p := addTaskWorktree(t, st, "backend", "P")
	agent := agentOf(p)
	worktreeIn := func(repo string) *task.Worktree {
		return &task.Worktree{Name: "P", Repo: "github.com/acme/" + repo, RepoName: repo, Path: filepath.Join(p.Folder, repo)}
	}
	const changed = "task 'P' isn't the one wisp checked: it was made or replaced meanwhile; run wisp add again"
	for _, c := range []struct {
		name    string
		by      actor.Actor
		checked task.ID
	}{
		{"the agent's, checked as a new task", agent, ""},
		{"yours, checked as a task that's gone", actor.Actor{Kind: actor.User}, task.ID(fakeTask(9))},
	} {
		if err := recordAdd(st, worktreeIn("frontend"), p.Folder, c.by, c.checked); err == nil || err.Error() != changed {
			t.Errorf("%s: err = %v, want %q", c.name, err, changed)
		}
	}
	if got, err := task.Members(st, p.TaskID); err != nil || len(got) != 1 {
		t.Fatalf("P's members = %d (%v), want backend alone", len(got), err)
	}
	if err := recordAdd(st, worktreeIn("frontend"), p.Folder, agent, p.TaskID); err != nil {
		t.Errorf("checked as P: %v", err)
	}
	if err := recordAdd(st, worktreeIn("data"), p.Folder, actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Errorf("your add: %v", err)
	}
}

// claudeOnPath puts a stand-in claude, which is never run, in a folder
// that is the whole PATH, and gives its path.
func claudeOnPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return bin
}

// An agent window's command is typed through wisp agent, so its agent
// gets a token, when it runs Claude by a program on PATH; any other
// window's is typed as it is.
func TestAnAgentWindowsLineGoesThroughWispAgent(t *testing.T) {
	bin := claudeOnPath(t)
	wisp := shellQuote(process.Self())
	for _, c := range []struct {
		spec winSpec
		want string
	}{
		{winSpec{"claude", "/wt", "claude --permission-mode=auto", true}, wisp + " agent claude -- claude --permission-mode=auto"},
		{winSpec{"claude", "/wt", bin, true}, wisp + " agent claude -- " + bin},
		{winSpec{"omp", "/wt", "omp", true}, "omp"},
		{winSpec{"claude", "/wt", "FOO=1 claude", true}, "FOO=1 claude"},
		{winSpec{"backend:claude", "/wt", "claude", false}, "claude"},
		{winSpec{"backend:shell", "/wt", "", false}, ""},
	} {
		if got := windowLine(c.spec); got != c.want {
			t.Errorf("windowLine(%+v) = %q, want %q", c.spec, got, c.want)
		}
	}
}

// wisp agent can run only a program: a line the shell must run itself (a
// builtin or keyword first, or a claude that is an alias or a function,
// found on no PATH) is typed as it is, and its agent starts without a
// token, as before.
func TestALineOnlyTheShellCanRunIsTypedAsItIs(t *testing.T) {
	claudeOnPath(t)
	for _, line := range []string{"exec claude", "command claude --model opus", "builtin claude", "time claude", "noglob claude"} {
		if got := agentLine(line); got != line {
			t.Errorf("agentLine(%q) = %q, want it typed as it is", line, got)
		}
	}
	t.Setenv("PATH", t.TempDir()) // claude is an alias or a function
	if got := agentLine("claude --model opus"); got != "claude --model opus" {
		t.Errorf("agentLine of a claude on no PATH = %q, want it typed as it is", got)
	}
}
