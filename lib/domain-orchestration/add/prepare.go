package add

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	rebuild "wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/trash"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Usage is wisp add's usage line. wire.UsageAdd is the CLI's copy, which
// wispd's TestWireVocabularyMatchesTheDomains keeps the same.
const Usage = `usage: wisp add <task> [base-ref] [--repos a,b] [--about "<outcome>"] [--brief <file>] [--no-attach]`

// Request is a wisp add as its caller asked for it: the task (empty, with
// Repos, for the task the caller's folder is in), the base ref, the
// outcome line, the brief's text (read by the caller) and whether a brief
// was given at all (an empty file is one), the repos, and whether to
// attach once the add completes.
type Request struct {
	Name, Base, About, Brief string
	BriefGiven               bool
	Repos                    []string
	NoAttach                 bool
}

// Line is a line Prepare says, on stdout or stderr.
type Line struct {
	Text   string
	Stdout bool
}

// Prepared is what Prepare planned: the run to start, the lines to say
// first, and the session to attach to once the run completes ("" for
// none: an agent's add never takes over your screen, nor does one with
// --no-attach). NoRun is an add with nothing to run (every repo is in the
// task, and its session runs): the lines say what it did, at most set the
// outcome line, and Begin is empty.
type Prepared struct {
	Begin  run.Begin
	Lines  []Line
	NoRun  bool
	Attach string
}

// Prepare is wisp add's checks and plan, for ctx's caller in the folder
// cwd: a task folder holding a worktree of each repo, one session named
// after the task with the agent at the task folder and each repo's
// windows, and each repo's setup in its own window, side by side. Repos
// already in the task are skipped, so this also adds a repo to a task,
// running or not. Its checks run before anything is made; an unfinished
// add of a new task of this name is the error, parked or busy. A run that
// holds an existing task is met when the run starts (run.Engine.Start).
//
// Another add of the same new name can record the task after this one
// looked for it and found none. A repo's record then turns up in the task,
// and Prepare plans once more, to join the task the other add made. An
// add that couldn't ask to join it, as one with a brief or an agent's
// outside its scope, isn't refused for what it never asked: it gets the
// conflict, and runs wisp add again.
func Prepare(ctx context.Context, st *sqlite.Store, cfg Config, req Request, cwd string) (Prepared, error) {
	p, err := prepare(ctx, st, cfg, req, cwd)
	var made madeMeanwhile
	if errors.As(err, &made) && canJoin(ctx, req, made.task) {
		p, err = prepare(ctx, st, cfg, req, cwd)
	}
	return p, err
}

// canJoin says whether req may join the task t, as a plan for an add to
// it checks: with no brief, and with the scope table allowing ctx's
// caller task/add-repo on t.
func canJoin(ctx context.Context, req Request, t task.ID) bool {
	if req.Brief != "" || req.BriefGiven {
		return false
	}
	return check.Check(ctx, "task", "add-repo", check.Facts{Task: string(t)}) == nil
}

// madeMeanwhile is prepare finding a repo's record in task, the task it
// planned to make: another add made it after prepare looked for it.
type madeMeanwhile struct {
	name string
	task task.ID
}

func (e madeMeanwhile) Error() string {
	return fmt.Sprintf("task '%s' was made or replaced meanwhile; run wisp add again", e.name)
}

func (madeMeanwhile) ErrCode() errs.Code { return errs.Conflict }

func prepare(ctx context.Context, st *sqlite.Store, cfg Config, req Request, cwd string) (Prepared, error) {
	var p Prepared
	req, err := Check(ctx, req, cwd)
	if err != nil {
		return p, err
	}
	name := req.Name
	if name == "" && len(req.Repos) > 0 {
		// With --repos and no name, inside a task, the repos join that task.
		if t, err := task.Current(st.DB, cwd); err == nil && t != nil {
			name = t.Name
		}
	}
	if name == "" || len(req.Repos) == 0 {
		return p, errs.UsageText(Usage)
	}
	if err := task.ValidateName(name); err != nil {
		return p, err
	}
	baseRef := req.Base
	if baseRef == "" {
		baseRef = cfg.Worktree.DefaultBaseRef
	}
	folder := filepath.Join(cfg.Task.TasksDir, name)
	if err := task.RefuseRepoName(st, name, req.Repos); err != nil {
		return p, err
	}
	by, _ := actor.From(ctx)
	agent := by.Kind == actor.Agent
	about := req.About

	t, err := findTask(st, name)
	if err != nil {
		return p, err
	}
	var members []*task.Worktree
	newTask := false
	var checked task.ID // the task the scope table allowed; none for a new one
	if t != nil {
		// An agent adds to its own task or a sub task, or starts one:
		// adding to another would change someone else's work, or resume it.
		if err := check.Check(ctx, "task", "add-repo", check.Facts{Task: string(t.ID)}); err != nil {
			return p, err
		}
		checked = t.ID
		if req.Brief != "" || req.BriefGiven {
			return p, errs.New(errs.Usage, "--brief is only for a new task")
		}
		tg, err := task.TargetOf(st.DB, t)
		if err != nil {
			return p, err
		}
		// A task made in the old layout is joined once it's moved.
		if tg.OldLayout(cfg.Task.TasksDir) {
			return p, errs.New(errs.Conflict, "%s is in the old layout: run wisp migrate first", tg.Name())
		}
		members = tg.Members
	} else {
		// An add of this name cut short before its records holds a lock
		// no other add knows: it is the error, parked or busy.
		if err := meetAddOfName(st, name); err != nil {
			return p, err
		}
		if exists(folder) {
			return p, errs.New(errs.Conflict, "%s exists and isn't a task's folder", folder)
		}
		newTask = true
	}
	lookedForTask()
	inTask := map[string]bool{}
	for _, m := range members {
		inTask[m.RepoName] = true
	}

	current := repo.MainCheckout(ctx, cwd)
	var memberRepos []string
	for _, m := range members {
		if worktree.IsWorktree(m.Path) {
			if dir := repo.MainCheckout(ctx, m.Path); dir != "" && !slices.Contains(memberRepos, dir) {
				memberRepos = append(memberRepos, dir)
			}
		}
	}
	known := map[string]string{}
	if all, err := task.List(st); err == nil {
		for _, w := range all {
			if _, ok := known[w.RepoName]; !ok && worktree.IsWorktree(w.Path) {
				if dir := repo.MainCheckout(ctx, w.Path); dir != "" {
					known[w.RepoName] = dir
				}
			}
		}
	}

	// Every repo is found and checked before anything is made.
	now := time.Now().UTC()
	var added []Repo
	already := func(r string) {
		p.Lines = append(p.Lines, Line{Text: fmt.Sprintf("wisp: %s is already in %s", r, name), Stdout: true})
	}
	for _, r := range req.Repos {
		if inTask[r] {
			already(r)
			continue
		}
		inTask[r] = true
		dir, err := repo.Find(r, current, memberRepos, known, worktree.IsWorktree)
		if err != nil {
			return p, err
		}
		w := &task.Worktree{Name: name, Repo: repo.Of(ctx, dir), RepoName: r, Path: filepath.Join(folder, r)}
		// The repo's worktree of the same name from the old layout holds
		// the branch; it joins the task when wisp migrate moves it. A record
		// already in this task is another add's that got there first, after
		// the task's repos were read: the repo is in the task. When this add
		// found no task, that add made it meanwhile.
		if existing, _ := task.ResolveWorktree(st, w.Qualified(), ""); existing != nil {
			if existing.InTask && existing.Folder == folder {
				if newTask {
					return p, madeMeanwhile{name: name, task: existing.TaskID}
				}
				already(r)
				continue
			}
			return p, errs.New(errs.Conflict, "%s is in the old layout: run wisp migrate first", w.Qualified())
		}
		if exists(w.Path) {
			return p, errs.New(errs.Conflict, "%s already exists", w.Path)
		}
		added = append(added, Repo{Repo: w.Repo, RepoName: r, Dir: dir, Path: w.Path,
			WorktreeID: worktree.NewID(now), HasSetup: len(cfg.Repo.SetupFor(w.Repo)) > 0})
	}
	if req.Brief != "" && len(added) > 0 && about == "" {
		about = BriefOutcome(req.Brief)
	}
	running := tmux.SessionExists(name)
	if len(added) == 0 && running {
		// Nothing to add to a running task: at most its outcome line.
		p.NoRun = true
		if about != "" && t != nil {
			return p, setAbout(ctx, st, t, about)
		}
		return p, nil
	}

	in := Input{
		Name: name, Folder: folder, BaseRef: baseRef, New: newTask, Checked: checked, Repos: added,
		Running: running, Agent: agent, About: about, CreatedAt: now, Logs: runs.LogDir(st),
		TrashDir: trash.DirFor(cfg.Task.TasksDir, cfg.Worktree.OldRoot, folder),
	}
	if newTask {
		in.TaskID = qid.NewOf[qid.Task](now)
		if agent {
			in.Parent = task.ID(by.TaskID) // an agent's new task is a sub task of its own
		}
		in.Brief = req.Brief
	} else {
		in.TaskID = t.ID
	}
	for _, m := range members {
		in.Existing = append(in.Existing, m.ID)
	}
	p.Begin = run.Begin{
		Workflow: Name, Plan: Plan(in), LockKey: string(in.TaskID), TaskID: in.TaskID.Qid(), Task: name,
		Input: in, MakesTask: newTask,
	}
	if !agent && !req.NoAttach {
		p.Attach = name
	}
	return p, nil
}

// Check is an add's checks of the request's own words, which need no
// config, so wispd makes them before it reads config.toml, as wisp add
// did: with a name and no repos, the repo of the caller's folder cwd,
// found before the name is checked (repoOf), then the name. It gives req
// with that repo.
func Check(ctx context.Context, req Request, cwd string) (Request, error) {
	if req.Name == "" {
		return req, nil
	}
	if len(req.Repos) == 0 {
		r, err := repoOf(ctx, cwd)
		if err != nil {
			return req, err
		}
		req.Repos = []string{r}
	}
	return req, task.ValidateName(req.Name)
}

// repoOf is the name of the repo the caller's folder cwd is in, for an
// add that names none (repo.DetectRepoNameIn). A request with no folder
// is in no repo: wispd's own folder is never the caller's.
func repoOf(ctx context.Context, cwd string) (string, error) {
	r, err := "", errors.New("no folder")
	if cwd != "" {
		r, err = repo.DetectRepoNameIn(ctx, cwd)
	}
	if err != nil {
		return "", errs.New(errs.Usage, "wisp add must be run from within a git repository, or name repos with --repos")
	}
	return r, nil
}

// findTask is the task called name, nil for none.
func findTask(st *sqlite.Store, name string) (*task.Task, error) {
	t, err := task.FindTask(st, name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

// meetAddOfName is Decisions 12 and 14 for an add of a task that doesn't
// exist yet. Its run locks the id its own plan gives the task, which no
// other add knows: an add of the same name cut short before its records
// holds a lock nobody else meets. So an unfinished add that makes a task
// of this name counts as the holder: parked, it is the parked error;
// else wispd runs it, and it is busy.
func meetAddOfName(st *sqlite.Store, name string) error {
	unfinished, err := run.Unfinished(st.DB)
	if err != nil {
		return err
	}
	for _, h := range unfinished {
		if h.Workflow == Name && h.MakesTask && h.Task == name {
			if h.State == run.Parked {
				return &run.ParkedError{Run: h, Held: true}
			}
			return &run.BusyError{Holder: h}
		}
	}
	return nil
}

// setAbout sets t's outcome line and records about_set, as ctx's caller,
// in one transaction, as wisp about does.
func setAbout(ctx context.Context, st *sqlite.Store, t *task.Task, text string) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if _, err := task.SetAboutIn(ctx, tx, t.ID, text); err != nil {
		return err
	}
	if err := log.RecordIn(ctx, tx, log.Event{Kind: log.AboutSet, Task: t.Name, TaskID: t.ID.Qid(),
		Detail: map[string]any{"about": text}}); err != nil {
		return err
	}
	return tx.Commit()
}

// BriefOutcome is a brief's outcome line: its first non-empty line, with
// leading # characters and spaces stripped, on one line.
func BriefOutcome(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#")); line != "" {
			return strings.Join(strings.Fields(line), " ")
		}
	}
	return ""
}

// lookedForTask runs once Prepare has looked for the task; a test lands
// another add's records there.
var lookedForTask = func() {}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// completed is what follows an add that completed, wherever it ran: its
// task's skills are linked again (rebuild.LinkSkills), as a resumed run
// skips the settings step that links them when the task's settings file
// is there, saying on out what failed, always, and which skills it
// didn't link when a link changed; then what the add tells its caller
// goes on stdout (tellAdded).
func completed(_ context.Context, st *sqlite.Store, r run.Run, out, stdout io.Writer) {
	in, err := inputOf(r)
	if err != nil {
		fmt.Fprintf(out, "wisp: warning: %v\n", err)
		return
	}
	if ms, err := task.Members(st, in.TaskID); err != nil {
		fmt.Fprintf(out, "wisp: warning: not linking %s's skills: %v\n", in.Name, err)
	} else {
		rebuild.LinkSkills(out, in.Folder, ms, false)
	}
	if err := tellAdded(r, in, stdout); err != nil {
		fmt.Fprintf(out, "wisp: warning: %v\n", err)
	}
}

// tellAdded says on stdout what a completed add tells its caller, read
// from the run alone, so it says the same wherever the add finished. An
// agent's add to a task it kept stopped says so for each new worktree;
// any other agent's add says where each worktree is and how to wait for
// its setup. Your add says nothing.
func tellAdded(r run.Run, in Input, stdout io.Writer) error {
	res, err := ResultOf(r)
	if err != nil {
		return err
	}
	address := func(rp Repo) string { return in.Name + "/" + rp.RepoName }
	if res.KeptStopped {
		// The agent's task was stopped, before the add or while it ran,
		// as when the user archives it. An agent's add doesn't bring it
		// back; the new worktree is kept, archived when the task is, with
		// a setup that never ran, so resume sets it up.
		what := "its session stopped meanwhile"
		if res.Archived {
			what = "it was archived meanwhile, and the new worktree is archived with it"
		}
		for _, rp := range in.Repos {
			fmt.Fprintf(stdout, "wisp: added %s, but %s; the user's wisp resume %s brings the task back\n", address(rp), what, in.Name)
		}
		return nil
	}
	if !in.Agent {
		return nil
	}
	for _, rp := range in.Repos {
		fmt.Fprintf(stdout, "wisp: added %s\n  folder: %s\n", address(rp), rp.Path)
		if res.SetupRuns[rp.RepoName] != "" {
			fmt.Fprintf(stdout, "  setup: running in the %s window; wisp setup --wait %s waits for it to finish\n",
				runs.WindowName(rp.RepoName, true), address(rp))
		} else {
			fmt.Fprintf(stdout, "  setup: none\n")
		}
	}
	return nil
}
