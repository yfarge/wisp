package command

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-orchestration/add"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	repopkg "wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/pane"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/taskhook"
)

// winSpec is one window to open: its name, folder and command, and whether
// it is an agent window, whose command is typed through wisp agent.
type winSpec struct {
	name, dir, cmd string
	agent          bool
}

// windowLine is the line typed into a window: an agent window's command
// goes through wisp agent (agentLine).
func windowLine(s winSpec) string {
	if s.agent {
		return agentLine(s.cmd)
	}
	return s.cmd
}

// agentLine is the line that starts an agent with command cmd. When the
// claude adapter recognises cmd and its first word is a program on PATH,
// it is `wisp agent claude -- cmd`, so wispd starts the pane's agent and
// the agent runs with its token. Any other line is typed as it is, and its
// agent starts without a token: wisp agent runs only a program, and the
// pane's shell must run a line that starts with a builtin or keyword
// (exec claude), an alias or function (a claude found on no PATH), or a
// variable (FOO=1 claude).
func agentLine(cmd string) string {
	f := strings.Fields(cmd)
	if len(f) == 0 || strings.Contains(f[0], "=") || shellWords[f[0]] || !(claudeh.Adapter{}).Recognises(f) {
		return cmd
	}
	if _, err := exec.LookPath(f[0]); err != nil {
		return cmd
	}
	return shellQuote(process.Self()) + " agent claude -- " + cmd
}

// shellWords are the builtins and keywords that run the command after
// them: a line starting with one is the shell's to run.
var shellWords = map[string]bool{
	"exec": true, "command": true, "builtin": true, "eval": true, "source": true, ".": true,
	"time": true, "noglob": true, "nocorrect": true, "-": true,
	"if": true, "while": true, "until": true, "for": true, "case": true, "!": true,
	"{": true, "(": true, "[[": true, "coproc": true, "function": true,
}

// taskWindows lays out a task's session: each agent window once, at the
// task folder, so one Claude works across the repos; every other window
// once per repo, named repo:window, in that repo's worktree.
func taskWindows(cfg *config.Config, members []*task.Worktree, exePath string, hasSetup func(*task.Worktree) bool) []winSpec {
	var out []winSpec
	for _, win := range cfg.Windows {
		if isAgentCommand(win.Command, cfg.Restore.Allow) {
			out = append(out, winSpec{win.Name, members[0].Folder, win.Command, true})
		}
	}
	for _, w := range members {
		out = append(out, repoWindows(cfg, w, exePath, hasSetup(w))...)
	}
	return out
}

// repoWindows are one repo's windows in a task.
func repoWindows(cfg *config.Config, w *task.Worktree, exePath string, hasSetup bool) []winSpec {
	var out []winSpec
	for _, win := range cfg.Windows {
		if isAgentCommand(win.Command, cfg.Restore.Allow) {
			continue
		}
		out = append(out, winSpec{w.RepoName + ":" + win.Name, w.Path, waitWrap(win, w, exePath, hasSetup), false})
	}
	return out
}

// waitWrap holds a wait_for_setup window's command until setup succeeds.
func waitWrap(win config.Window, w *task.Worktree, exePath string, hasSetup bool) string {
	if hasSetup && win.WaitForSetup && win.Command != "" {
		return shellQuote(exePath) + " setup --wait " + shellQuote(w.Address()) + " && " + win.Command
	}
	return win.Command
}

// isAgentCommand reports whether a window's command starts an agent.
func isAgentCommand(command string, allow []string) bool {
	f := strings.Fields(command)
	if len(f) == 0 {
		return false
	}
	for _, a := range allow {
		if filepath.Base(f[0]) == a {
			return true
		}
	}
	return false
}

// setupWindowName is the window a worktree's setup runs in, by
// runs.WindowName.
func setupWindowName(w *task.Worktree) string {
	return setupruns.WindowName(w.RepoName, w.InTask)
}

func isSetupWindow(name string) bool { return pane.IsSetupWindow(name) }

// windowOwner finds the task member a repo:window belongs to, and the
// window's name in the config; nil for the task's own windows.
func windowOwner(name string, members []*task.Worktree) (*task.Worktree, string) {
	if repo, base, ok := strings.Cut(name, ":"); ok {
		for _, m := range members {
			if m.RepoName == repo {
				return m, base
			}
		}
	}
	return nil, name
}

// openWindows opens windows in a session, creating the session with the
// first when it isn't running. Windows are addressed by id, since names
// like backend:server read as targets. None of them gets an agent's
// variables (actor.AgentVars): what runs in them isn't the agent that may
// have run wisp.
func openWindows(session string, id task.ID, env map[string]string, specs []winSpec) error {
	for i, s := range specs {
		var out string
		var err error
		if i == 0 && !tmux.SessionExists(session) {
			out, err = tmux.NewSession(tmux.NewSessionOptions{Name: session, Window: s.name, Dir: s.dir, Format: "#{pane_id}", Env: env, ID: string(id)})
			if err == nil {
				err = keepAgentOut(session, out, s.dir)
			}
		} else {
			if i == 0 {
				_, err = tmux.KeepAgentOut(session)
			}
			if err == nil {
				out, err = tmux.NewWindow(session, s.name, s.dir, "#{pane_id}")
			}
		}
		if err != nil {
			return fmt.Errorf("opening %s in %s: %v", s.name, session, err)
		}
		if s.cmd != "" {
			if err := runIn(out, windowLine(s)); err != nil {
				return fmt.Errorf("running %s in %s: %v", s.name, session, err)
			}
		}
	}
	return nil
}

// keepAgentOut keeps an agent's variables (actor.AgentVars) out of a new
// session's windows; its first pane, which started before that could be
// done, starts again in dir if it got any.
func keepAgentOut(session, firstPane, dir string) error {
	had, err := tmux.KeepAgentOut(session)
	if err != nil || !had {
		return err
	}
	return tmux.RestartPane(firstPane, dir)
}

// findRepo finds a repo's main checkout from its short name: the repo
// you're in, a folder of that name beside it, beside the main checkout of
// each repo already in the task, or the repo of a recorded worktree.
// known maps short names to main checkouts from the records.
func findRepo(name, cwdRepo string, memberRepos []string, known map[string]string, isRepo func(string) bool) (string, error) {
	if cwdRepo != "" && filepath.Base(cwdRepo) == name {
		return cwdRepo, nil
	}
	var dirs []string
	for _, repo := range append([]string{cwdRepo}, memberRepos...) {
		if repo == "" {
			continue
		}
		dir := filepath.Dir(repo)
		if p := filepath.Join(dir, name); isRepo(p) {
			return p, nil
		}
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	if p, ok := known[name]; ok && isRepo(p) {
		return p, nil
	}
	if len(dirs) == 0 {
		return "", fmt.Errorf("can't find the %s repo: run wisp add from it or from a repo beside it", name)
	}
	return "", fmt.Errorf("can't find the %s repo: looked beside %s", name, strings.Join(dirs, ", "))
}

// addTask is wisp add: a task folder holding a worktree of each repo, one
// session named after the task with the agent at the task folder and each
// repo's windows, and each repo's setup in its own window, side by side.
// Repos already in the task are skipped, so this also adds a repo to a
// task, running or not.
//
// Its checks run here, before anything is made; then it plans the add
// (add.Plan), starts its run as you or the agent (startRun), which locks
// the task, and runs it here (runForeground). Until it completes, a
// failure or a Ctrl-C undoes it.
func addTask(name string, repos []string, baseRef string, opt addOptions) error {
	if err := task.ValidateName(name); err != nil {
		return err
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	briefText := ""
	if opt.Brief != "" {
		b, err := os.ReadFile(opt.Brief)
		if err != nil {
			return errs.New(errs.Internal, "reading the brief: %w", err)
		}
		briefText = string(b)
	}
	startPurge(cfg) // finishes deletions a remove left unfinished
	if baseRef == "" {
		baseRef = cfg.DefaultBaseRef
	}
	folder := filepath.Join(cfg.TasksDir, name)
	if err := refuseRepoName(st, name, repos); err != nil {
		return err
	}
	by := currentActor(st)
	agent := by.Kind == actor.Agent
	if agent {
		opt.NoAttach = true // an agent's add never takes over your screen
	}

	t, err := settledTask(st, by, name)
	if err != nil {
		return err
	}
	var members []*task.Worktree
	newTask := false
	var checked task.ID // the task the scope table allowed; none for a new one
	if t != nil {
		// An agent adds to its own task or a sub task, or starts one:
		// adding to another would change someone else's work, or resume it.
		if err := refuseAgent(by, "task", "add-repo", policycheck.Facts{Task: string(t.ID)}); err != nil {
			return err
		}
		checked = t.ID
		if opt.Brief != "" {
			return errs.New(errs.Usage, "--brief is only for a new task")
		}
		tg, err := task.TargetOf(st.DB, t)
		if err != nil {
			return err
		}
		// A task made in the old layout is joined once it's moved.
		if err := refuseOldLayout(cfg, tg); err != nil {
			return err
		}
		members = tg.Members
	} else if exists(folder) {
		return errs.New(errs.Conflict, "%s exists and isn't a task's folder", folder)
	} else {
		newTask = true
	}
	inTask := map[string]bool{}
	for _, m := range members {
		inTask[m.RepoName] = true
	}

	current := repopkg.MainCheckout(context.Background(), ".")
	var memberRepos []string
	for _, m := range members {
		if worktree.IsWorktree(m.Path) {
			if dir := repopkg.MainCheckout(context.Background(), m.Path); dir != "" && !slices.Contains(memberRepos, dir) {
				memberRepos = append(memberRepos, dir)
			}
		}
	}
	known := map[string]string{}
	if all, err := task.List(st); err == nil {
		for _, w := range all {
			if _, ok := known[w.RepoName]; !ok && worktree.IsWorktree(w.Path) {
				if dir := repopkg.MainCheckout(context.Background(), w.Path); dir != "" {
					known[w.RepoName] = dir
				}
			}
		}
	}

	// Every repo is found and checked before anything is made.
	now := time.Now().UTC()
	var added []add.Repo
	for _, repo := range repos {
		if inTask[repo] {
			fmt.Printf("wisp: %s is already in %s\n", repo, name)
			continue
		}
		inTask[repo] = true
		dir, err := findRepo(repo, current, memberRepos, known, worktree.IsWorktree)
		if err != nil {
			return err
		}
		w := &task.Worktree{Name: name, Repo: repopkg.Of(context.Background(), dir), RepoName: repo, Path: filepath.Join(folder, repo)}
		// The repo's worktree of the same name from the old layout holds
		// the branch; it joins the task when wisp migrate moves it. A record
		// already in this task is another add's that got there first, after
		// the task's repos were read: the repo is in the task.
		if existing, _ := task.ResolveWorktree(st, w.Qualified(), ""); existing != nil {
			if existing.InTask && existing.Folder == folder {
				fmt.Printf("wisp: %s is already in %s\n", repo, name)
				continue
			}
			return errs.New(errs.Conflict, "%s is in the old layout: run wisp migrate first", w.Qualified())
		}
		if exists(w.Path) {
			return errs.New(errs.Conflict, "%s already exists", w.Path)
		}
		added = append(added, add.Repo{Repo: w.Repo, RepoName: repo, Dir: dir, Path: w.Path,
			WorktreeID: worktree.NewID(now), HasSetup: len(cfg.SetupFor(w.Repo)) > 0})
	}
	if opt.Brief != "" && len(added) > 0 && opt.About == "" {
		opt.About = briefOutcome(briefText)
	}
	running := tmux.SessionExists(name)
	if len(added) == 0 && running {
		// Nothing to add to a running task: at most its outcome line.
		if opt.About != "" {
			return setAbout(st, t, opt.About)
		}
		return nil
	}

	in := add.Input{
		Name: name, Folder: folder, BaseRef: baseRef, New: newTask, Checked: checked, Repos: added,
		Running: running, Agent: agent, About: opt.About, CreatedAt: now, Logs: setupruns.LogDir(st),
		TrashDir: trashDirFor(cfg, folder),
	}
	if newTask {
		in.TaskID = qid.NewOf[qid.Task](now)
		if by.Kind == actor.Agent {
			in.Parent = task.ID(by.TaskID) // an agent's new task is a sub task of its own
		}
		if opt.Brief != "" {
			in.Brief = briefText
		}
	} else {
		in.TaskID = t.ID
	}
	for _, m := range members {
		in.Existing = append(in.Existing, m.ID)
	}
	ctx := context.Background()
	r, err := startRun(ctx, st, cfg, by, run.Begin{
		Workflow: add.Name, Plan: add.Plan(in), LockKey: string(in.TaskID), TaskID: in.TaskID.Qid(), Task: name,
		Input: in, MakesTask: newTask,
	})
	if err != nil {
		return err
	}
	e, err := newEngine(st, cfg, os.Stderr)
	if err != nil {
		return err
	}
	done, err := runForeground(ctx, e, r.ID)
	if err != nil {
		return err
	}
	relinkSkills(st, done)
	if kept, err := tellAdded(done); err != nil || kept {
		return err
	}
	if opt.NoAttach {
		return nil
	}
	if err := tmux.AttachOrSwitch(name); err != nil {
		return errs.New(errs.Internal, "failed to attach to tmux session: %w", err)
	}
	return nil
}

// settledTask is the task called name, nil for none, once no unfinished
// run holds it: wisp add plans from the task as it is, so a run cut short
// is finished first, and a parked or busy one is the error, as Start would
// meet it (Decisions 12, 14 and 29). An agent is refused a task outside
// its scope first, as it may not finish or wait on a run there.
func settledTask(st *sqlite.Store, by actor.Actor, name string) (*task.Task, error) {
	t, err := findTask(st, name)
	if err != nil {
		return nil, err
	}
	if t == nil {
		// An add of this name cut short before its records is finished
		// first, and may have made the task.
		err = meetAddOfName(st, by, name)
	} else if err = refuseAgent(by, "task", "add-repo", policycheck.Facts{Task: string(t.ID)}); err == nil {
		_, err = meetTaskHolder(st, by, t.ID)
	}
	if err != nil {
		return nil, err
	}
	return findTask(st, name)
}

// meetTaskHolder meets the unfinished run that holds the task id, if any
// (meetHolder): its lock key is the task's id. It gives the run it met,
// nil for none; with a nil error, that run is finished.
func meetTaskHolder(st *sqlite.Store, by actor.Actor, id task.ID) (*run.Run, error) {
	unfinished, err := run.Unfinished(st.DB)
	if err != nil {
		return nil, err
	}
	h, ok := unfinished[id.Qid()]
	if !ok {
		return nil, nil
	}
	return &h, meetHolder(by, h)
}

// completed reports whether h, a run meetTaskHolder met and finished,
// went forward and completed. One that was being undone ends cancelled
// or failed: it did nothing, and the command still has its own to do.
func completed(st *sqlite.Store, h *run.Run) (bool, error) {
	got, err := run.Get(st.DB, h.ID)
	if err != nil {
		return false, err
	}
	return got.State == run.Completed, nil
}

// meetAddOfName is Decisions 12 and 14 for an add of a task that doesn't
// exist yet. Its run locks the id its own plan gives the task, which no
// other add knows: an add of the same name cut short before its records
// holds a lock nobody else meets. So an unfinished add that makes a task
// of this name counts as the holder (meetHolder): parked or live, it is
// the error; interrupted, it is finished first, by the user or its own
// caller.
func meetAddOfName(st *sqlite.Store, by actor.Actor, name string) error {
	unfinished, err := run.Unfinished(st.DB)
	if err != nil {
		return err
	}
	for _, h := range unfinished {
		if h.Workflow == add.Name && h.MakesTask && h.Task == name {
			return meetHolder(by, h)
		}
	}
	return nil
}

// tellAdded says what a completed add tells its caller, read from the run
// alone, so it says the same wherever the add finished (wisp add, or the
// command that finished it after it was cut short). An agent's add to a
// task it kept stopped says so for each new worktree, and reports kept;
// any other agent's add says what tellAgent says. Your add says nothing.
func tellAdded(r run.Run) (kept bool, err error) {
	var in add.Input
	if err := json.Unmarshal(r.Input, &in); err != nil {
		return false, errs.New(errs.Internal, "reading the add's input: %w", err)
	}
	res, err := add.ResultOf(r)
	if err != nil {
		return false, err
	}
	worktrees := make([]*task.Worktree, len(in.Repos))
	runs := map[*task.Worktree]int64{}
	for i, rp := range in.Repos {
		worktrees[i] = &task.Worktree{ID: rp.WorktreeID, TaskID: in.TaskID, Name: in.Name, Repo: rp.Repo, RepoName: rp.RepoName,
			Path: rp.Path, TaskName: in.Name, Folder: in.Folder, InTask: true}
		runs[worktrees[i]] = res.SetupRuns[rp.RepoName]
	}
	if res.KeptStopped {
		// The agent's task was stopped, before the add or while it ran,
		// as when the user archives it. An agent's add doesn't bring it
		// back; the new worktree is kept, archived when the task is, with
		// a setup that never ran, so resume sets it up.
		what := "its session stopped meanwhile"
		if res.Archived {
			what = "it was archived meanwhile, and the new worktree is archived with it"
		}
		for _, w := range worktrees {
			fmt.Printf("wisp: added %s, but %s; the user's wisp resume %s brings the task back\n", w.Address(), what, in.Name)
		}
		return true, nil
	}
	if in.Agent {
		tellAgent(worktrees, runs)
	}
	return false, nil
}

// tellAgent says what an agent needs of each worktree its add made: where
// it is, and how to wait for its setup, which runs in its own window.
func tellAgent(added []*task.Worktree, runs map[*task.Worktree]int64) {
	for _, w := range added {
		fmt.Printf("wisp: added %s\n  folder: %s\n", w.Address(), w.Path)
		if runs[w] != 0 {
			fmt.Printf("  setup: running in the %s window; wisp setup --wait %s waits for it to finish\n", setupWindowName(w), w.Address())
		} else {
			fmt.Printf("  setup: none\n")
		}
	}
}

// writeTaskSettings writes the task folder's .claude/settings.json: the
// [task] settings, applied to every task, and the router that runs each
// repo's hooks for work in that repo. It replaces what's there, a link
// from an older wisp included (the link goes, not what it points at).
// Anything it can't do is a warning on w.
func writeTaskSettings(cfg *config.Config, folder string, w io.Writer) {
	var base []byte
	if p := cfg.Task.Settings; p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintf(w, "wisp: warning: [task] settings: %v; the task's settings have only the hook router\n", err)
		}
		base = b
	}
	data, err := taskhook.TaskSettings(base, process.Self())
	if err != nil && base != nil {
		fmt.Fprintf(w, "wisp: warning: [task] settings %s: %v; the task's settings have only the hook router\n", cfg.Task.Settings, err)
		data, err = taskhook.TaskSettings(nil, process.Self())
	}
	if err != nil {
		fmt.Fprintf(w, "wisp: warning: the task's settings: %v\n", err)
		return
	}
	path := filepath.Join(folder, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fmt.Fprintf(w, "wisp: warning: writing %s: %v\n", path, err)
		return
	}
	// Written beside it and renamed over it: a rename replaces a link
	// itself, and Claude Code never reads half a file.
	tmp := path + ".wisp-tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		fmt.Fprintf(w, "wisp: warning: writing %s: %v\n", path, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		fmt.Fprintf(w, "wisp: warning: writing %s: %v\n", path, err)
	}
}

// refuseRepoName keeps a task from being named like a repo, which would
// make <task>/<repo> read either way round; in the old layout a repo's
// worktrees also live in a folder named after it.
func refuseRepoName(st *sqlite.Store, name string, repos []string) error {
	taken := slices.Contains(repos, name)
	if all, err := task.List(st); err == nil {
		for _, w := range all {
			taken = taken || w.RepoName == name
		}
	}
	if taken {
		return errs.New(errs.Conflict, "%s is a repo's name; name the task something else", name)
	}
	return nil
}
