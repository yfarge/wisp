package add

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	agentconfig "wisp/lib/domain-agent/config"
	"wisp/lib/domain-agent/harness/claude"
	rebuild "wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	repoconfig "wisp/lib/domain-repo/config"
	sessionconfig "wisp/lib/domain-session/config"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	setupconfig "wisp/lib/domain-setup/config"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-setup/runs"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/skills"
	"wisp/lib/domain-task/task"
	worktreeconfig "wisp/lib/domain-worktree/config"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Config is what add reads of config.toml: each domain's section it
// needs. wispd reads it for each request, and converts it from its own.
type Config struct {
	Task     taskconfig.Section
	Worktree worktreeconfig.Section
	Repo     repoconfig.Section
	Setup    setupconfig.Section
	Session  sessionconfig.Section
	Agent    agentconfig.Section
}

// Deps are what the add's activities work with: the store, the config,
// wisp's path (Exe), which its windows and agents' lines run, and Logf,
// for bookkeeping that failed and doesn't fail the add.
type Deps struct {
	Store  *sqlite.Store
	Config Config
	Exe    string
	Logf   func(format string, args ...any)
}

// rebuilder is resume's Deps for d.
func (d Deps) rebuilder() rebuild.Deps {
	return rebuild.Deps{Store: d.Store, Exe: d.Exe, Logf: d.Logf,
		Config: rebuild.Config{Repo: d.Config.Repo, Session: d.Config.Session, Agent: d.Config.Agent}}
}

// steps are what the add's activities do outside its records: opening a
// session's layout, rebuilding a stopped session, the task's Claude
// settings, and a repo's teardown. Each checks the policy first, as the
// caller ctx carries. Tests stand in for those that need tmux.
type steps struct {
	// Settings writes the task's .claude/settings.json in folder, and
	// links its repos' skills. A file it can't write is a warning on out,
	// not an error.
	Settings func(ctx context.Context, taskID task.ID, folder string, out io.Writer) error
	// OpenSession opens a new task's session and its windows; setupRuns
	// are the setup runs by repo name, for the windows that wait for
	// setup. What it says goes on stdout.
	OpenSession func(ctx context.Context, in Input, setupRuns map[string]int64, stdout io.Writer) error
	// OpenRepoWindows opens one repo's windows in the task's running
	// session; setupRun is its setup run, 0 for none.
	OpenRepoWindows func(ctx context.Context, in Input, repo string, setupRun int64) error
	// ResumeSession brings your stopped task back, as wisp resume does:
	// it unarchives the task, records task_resumed (with ctx's run), and
	// rebuilds its session. A checked activity has no transaction of its
	// own, so these writes are its own. It reports whether it did that: a
	// session of the task running already is left as it is, and resumed
	// is false. When it fails after it unarchived the task, resumed is
	// true, so the caller can put the task back.
	ResumeSession func(ctx context.Context, in Input) (resumed bool, err error)
	// OpenSetupWindow opens the repo's setup window, which runs setupRun.
	OpenSetupWindow func(ctx context.Context, in Input, repo string, setupRun int64) error
	// InTx runs f in one transaction of wisp's database, for the add to
	// the task taskID, and commits it when f returns nil: a checked
	// activity has no transaction of its own. It checks task/add-repo on
	// the task first; what f calls checks its own key.
	InTx func(ctx context.Context, taskID task.ID, f func(tx sqlite.Tx) error) error
	// SetupStarted reports whether setup run id started: its window
	// recorded its pane (Decision 34).
	SetupStarted func(ctx context.Context, id int64) (bool, error)
	// Teardown runs rp's teardown commands in its worktree, as wisp
	// remove does (runs.Teardown).
	Teardown func(ctx context.Context, in Input, rp Repo) error
}

// Workflow is add, its activities working with d. Once a run completes,
// its Completed links the task's skills again and says what the add
// tells its caller.
func Workflow(d Deps) run.Workflow {
	w := workflow(d.steps())
	w.Completed = completed
	return w
}

// steps are the add's steps, done for real.
func (d Deps) steps() steps {
	st := d.Store
	rb := d.rebuilder()
	return steps{
		// Settings writes the task's Claude settings, then links its
		// repos' skills, as the task's repos just changed.
		Settings: func(ctx context.Context, taskID task.ID, folder string, out io.Writer) error {
			if err := check.Check(ctx, "task", "add-repo", check.Facts{Task: string(taskID)}); err != nil {
				return err
			}
			claude.WriteTaskSettings(d.Config.Task.Task.Settings, folder, d.Exe, out)
			ms, err := task.Members(st, taskID)
			if err != nil {
				return err
			}
			LinkSkills(out, folder, ms, true)
			return nil
		},
		// OpenSession lays out a new task's session: its agent windows and
		// each repo's, the first agent on the brief, tagged with the task.
		// A session of the task's name that wisp didn't make gets the
		// repos' windows alone, as before. It may be tried again after it
		// opened some: the session tagged with the task, or the one of its
		// name, gets only the windows it hasn't got yet (session.Unopened).
		OpenSession: func(ctx context.Context, in Input, setupRuns map[string]int64, stdout io.Writer) error {
			if err := check.Check(ctx, "task", "add-repo", check.Facts{Task: string(in.TaskID)}); err != nil {
				return err
			}
			added, err := addedWorktrees(st, in)
			if err != nil {
				return err
			}
			hasRun := func(w *task.Worktree) bool { return setupRuns[w.RepoName] != 0 }
			tags, err := sessionTags(st, in)
			if err != nil {
				return err
			}
			if name := session.Tagged(in.TaskID.Qid()); name != "" {
				return rb.Open(ctx, name, session.Unopened(name, rb.LayoutOf(added, hasRun)), tags)
			}
			if tmux.SessionExists(in.Name) {
				for _, w := range added {
					if err := rb.Open(ctx, in.Name, session.Unopened(in.Name, rb.RepoLayoutOf(w, hasRun(w))), tags); err != nil {
						return err
					}
				}
				return nil
			}
			ws := rb.LayoutOf(added, hasRun)
			if in.Brief != "" && !withBrief(ws, filepath.Join(in.Folder, "BRIEF.md")) {
				fmt.Fprintln(stdout, "wisp: no agent window in the config to start on the brief; BRIEF.md is in the task folder")
			}
			return rb.Open(ctx, in.Name, ws, tags)
		},
		// OpenRepoWindows opens a repo's windows in the task's session,
		// that is, the one tagged with the task (session.Tagged), else the
		// one of its name: only those it hasn't got yet, as it may be
		// tried again.
		OpenRepoWindows: func(ctx context.Context, in Input, repo string, setupRun int64) error {
			if err := check.Check(ctx, "task", "add-repo", check.Facts{Task: string(in.TaskID)}); err != nil {
				return err
			}
			w, err := addedWorktree(st, in, repo)
			if err != nil {
				return err
			}
			tags, err := sessionTags(st, in)
			if err != nil {
				return err
			}
			name := session.Tagged(in.TaskID.Qid())
			if name == "" {
				name = in.Name
			}
			return rb.Open(ctx, name, session.Unopened(name, rb.RepoLayoutOf(w, setupRun != 0)), tags)
		},
		// ResumeSession brings the task in's add joins back as it was
		// before the add, as wisp resume does, unless its session runs by
		// now: it unarchives the task and records task_resumed, with ctx's
		// run, in one transaction, then rebuilds the session from the
		// worktrees the task had before (Existing) and starts their
		// agents. It reports whether it did that: true from the unarchive
		// on, even when what follows fails.
		ResumeSession: func(ctx context.Context, in Input) (bool, error) {
			if err := check.Check(ctx, "task", "resume", check.Facts{Task: string(in.TaskID)}); err != nil {
				return false, err
			}
			if session.Tagged(in.TaskID.Qid()) != "" || tmux.SessionExists(in.Name) {
				return false, nil
			}
			if err := unarchiveResumed(ctx, st, in.TaskID, in.Name); err != nil {
				return false, err
			}
			ms, err := task.Members(st, in.TaskID)
			if err != nil {
				return true, err
			}
			var old []*task.Worktree
			for _, m := range ms {
				if slices.Contains(in.Existing, m.ID) {
					old = append(old, m)
				}
			}
			if len(old) == 0 {
				return true, errs.New(errs.Internal, "%s has none of the worktrees it had before this add", in.Name)
			}
			snap, _ := snapshot.Get(st, in.TaskID.Qid())
			starts, err := rebuild.Rebuild(ctx, rb, old, snap, rb.Records([]string{string(in.TaskID)}))
			if err != nil {
				return true, err
			}
			agent.Starts(ctx, starts, d.Exe, tmux.SendLine)
			return true, nil
		},
		// OpenSetupWindow opens a repo's setup window, running setupRun.
		OpenSetupWindow: func(ctx context.Context, in Input, repo string, setupRun int64) error {
			if err := check.Check(ctx, "task", "setup", check.Facts{Task: string(in.TaskID)}); err != nil {
				return err
			}
			w, err := addedWorktree(st, in, repo)
			if err != nil {
				return err
			}
			return rb.OpenSetupWindow(w, setupRun)
		},
		// InTx runs f in one transaction, for the add to the task taskID.
		InTx: func(ctx context.Context, taskID task.ID, f func(tx sqlite.Tx) error) error {
			if err := check.Check(ctx, "task", "add-repo", check.Facts{Task: string(taskID)}); err != nil {
				return err
			}
			tx, err := st.DB.Begin()
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }() // a no-op once committed
			if err := f(tx); err != nil {
				return err
			}
			return tx.Commit()
		},
		SetupStarted: func(_ context.Context, id int64) (bool, error) {
			r, err := runs.Get(st, id)
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil // undone already: its row went with DeleteRun
			}
			if err != nil {
				return false, err
			}
			return r.PaneID != "", nil
		},
		// Teardown runs rp's teardown in its worktree, with the variables
		// its setup had, checking worktree/remove as who added it.
		Teardown: func(ctx context.Context, in Input, rp Repo) error {
			rows, err := worktree.ForIDs(st.DB, []worktree.ID{rp.WorktreeID})
			if err != nil {
				return err
			}
			w, ok := rows[rp.WorktreeID]
			if !ok {
				return errs.New(errs.Internal, "the add of %s has no record of its %s worktree", in.Name, rp.RepoName)
			}
			number, err := ports.Number(st.DB, in.TaskID.Qid())
			if err != nil {
				return err
			}
			env := scripts.Env{Name: in.Name, Repo: rp.Repo, WorktreePath: rp.Path, SessionName: in.Name, Exec: d.Config.Setup.Exec,
				Number: number, TaskQID: string(in.TaskID), TaskDisplayID: in.TaskID.DisplayID()}
			return runs.Teardown(ctx, runs.TeardownTarget{Worktree: w, TaskID: in.TaskID.Qid(), Dir: rp.Path,
				Commands: d.Config.Repo.TeardownFor(rp.Repo), Env: env})
		},
	}
}

// sessionTags are what a session the add makes carries: its task, and
// the task's number (rebuild.SessionEnv). A session that is there already
// keeps its own (session.Open), so one that stopped after a step looked
// for it is made again as the task's.
func sessionTags(st *sqlite.Store, in Input) (session.Tags, error) {
	number, err := rebuild.Number(st, in.TaskID, in.Name)
	if err != nil {
		return session.Tags{}, err
	}
	return session.Tags{Task: in.TaskID.Qid(), Env: rebuild.SessionEnv(number)}, nil
}

// teardownFailed is Decision 34's reason for a teardown that failed: the
// first line of why, and where to look. The run parks with it as it is
// (run.ReasonError).
func teardownFailed(ctx context.Context, err error) error {
	first := err.Error()
	for i, c := range first {
		if c == '\n' {
			first = first[:i]
			break
		}
	}
	return &run.ReasonError{Reason: fmt.Sprintf("teardown failed: %s; wisp workflow show %s", first, qid.Qid(log.RunOf(ctx)).DisplayID())}
}

// withBrief starts the first agent window's command on the brief saved at
// path: the shell reads the file into one argument, so what's typed into
// the pane is short and has no tabs, which a shell that isn't reading yet
// could cut off or take for completion. The shell drops the brief's
// trailing newlines. It reports whether there was an agent window.
func withBrief(ws []session.Window, path string) bool {
	for i, w := range ws {
		if w.Agent {
			ws[i].Command = w.Command + ` "$(cat ` + session.ShellQuote(path) + `)"`
			return true
		}
	}
	return false
}

// addedWorktrees are the worktrees in's add made, as recorded, in its
// repos' order.
func addedWorktrees(st *sqlite.Store, in Input) ([]*task.Worktree, error) {
	ms, err := task.Members(st, in.TaskID)
	if err != nil {
		return nil, err
	}
	byID := map[worktree.ID]*task.Worktree{}
	for _, m := range ms {
		byID[m.ID] = m
	}
	var out []*task.Worktree
	for _, r := range in.Repos {
		w, ok := byID[r.WorktreeID]
		if !ok {
			return nil, errs.New(errs.Internal, "the add of %s has no record of its %s worktree", in.Name, r.RepoName)
		}
		out = append(out, w)
	}
	return out, nil
}

// addedWorktree is the worktree of repo in's add made.
func addedWorktree(st *sqlite.Store, in Input, repo string) (*task.Worktree, error) {
	added, err := addedWorktrees(st, in)
	if err != nil {
		return nil, err
	}
	for _, w := range added {
		if w.RepoName == repo {
			return w, nil
		}
	}
	return nil, errs.New(errs.Internal, "the add of %s has no repo %s", in.Name, repo)
}

// unarchiveResumed brings back every worktree of the task taskID and
// records task_resumed, as ctx's caller and run, in one transaction.
func unarchiveResumed(ctx context.Context, st *sqlite.Store, taskID task.ID, name string) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ids, err := members.WorktreesOf(tx, taskID)
	if err != nil {
		return err
	}
	if err := worktree.SetArchived(tx, ids, false); err != nil {
		return err
	}
	if err := log.RecordIn(ctx, tx, log.Event{Kind: log.TaskResumed, Task: name, TaskID: taskID.Qid()}); err != nil {
		return err
	}
	return tx.Commit()
}

// LinkSkills links the skills of a task's worktrees into its folder
// (skills.Reconcile), the repos taken in the order they joined the task.
// It says on out what failed, always, and which skills it didn't link (a
// clash, or something else at the name) when reposChanged, or when a link
// changed: a run that changes nothing stays quiet. It never fails. A
// record from the old layout is its own folder: nothing is linked.
func LinkSkills(out io.Writer, folder string, ms []*task.Worktree, reposChanged bool) skills.Result {
	ws := slices.Clone(ms)
	slices.SortStableFunc(ws, func(a, b *task.Worktree) int { return a.CreatedAt.Compare(b.CreatedAt) })
	var repos []skills.Repo
	for _, w := range ws {
		if w.InTask {
			repos = append(repos, skills.Repo{Name: w.RepoName, Path: w.Path})
		}
	}
	if folder == "" || len(repos) == 0 {
		return skills.Result{}
	}
	res := skills.Reconcile(folder, repos)
	lines := res.Errors
	if reposChanged || res.Changed > 0 {
		lines = slices.Concat(res.Skipped, res.Errors)
	}
	for _, line := range lines {
		fmt.Fprintf(out, "wisp: %s\n", line)
	}
	return res
}

// inputOf is the input of add run r.
func inputOf(r run.Run) (Input, error) {
	var in Input
	if err := json.Unmarshal(r.Input, &in); err != nil {
		return in, errs.New(errs.Internal, "reading the add's input: %w", err)
	}
	return in, nil
}
