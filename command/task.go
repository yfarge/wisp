package command

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	repopkg "wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	setupruns "wisp/lib/domain-setup/runs"
	taskmembers "wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/taskhook"
)

// winSpec is one window to open: its name, folder and command.
type winSpec struct{ name, dir, cmd string }

// taskWindows lays out a task's session: each agent window once, at the
// task folder, so one Claude works across the repos; every other window
// once per repo, named repo:window, in that repo's worktree.
func taskWindows(cfg *config.Config, members []*task.Worktree, exePath string, hasSetup func(*task.Worktree) bool) []winSpec {
	var out []winSpec
	for _, win := range cfg.Windows {
		if isAgentCommand(win.Command, cfg.Restore.Allow) {
			out = append(out, winSpec{win.Name, members[0].Folder, win.Command})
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
		out = append(out, winSpec{w.RepoName + ":" + win.Name, w.Path, waitWrap(win, w, exePath, hasSetup)})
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

func isSetupWindow(name string) bool {
	return name == setupWindow || strings.HasSuffix(name, ":"+setupWindow)
}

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
// like backend:server read as targets. None of them gets CLAUDECODE: what
// runs in them isn't the agent that may have run wisp.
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
			if err := runIn(out, s.cmd); err != nil {
				return fmt.Errorf("running %s in %s: %v", s.name, session, err)
			}
		}
	}
	return nil
}

// keepAgentOut keeps CLAUDECODE out of a new session's windows; its first
// pane, which started before that could be done, starts again in dir if
// it got it.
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

// addRecords records a worktree in the task named by its name, in one
// transaction: the task with folder as its folder, when this is its first
// worktree (task), the worktree (worktree), its member row (taskmembers),
// and the new task's session (session). by is who adds it: an agent's new
// task is a sub task of the task it acts from, and the worktree records
// by as who added it, with a task and pane only for an agent. checked is
// the task the scope table allowed by to add to, "" for a new task: an
// agent's worktree goes only there, so a task of that name made, or
// removed and made again, since the check is refused. It fills in w.ID,
// TaskID, TaskName, Folder, InTask and AddedBy.
func addRecords(st *sqlite.Store, w *task.Worktree, folder string, by actor.Actor, checked task.ID) error {
	var parent task.ID
	w.AddedBy = worktree.AddedBy{Kind: by.Kind}
	if by.Kind == actor.Agent {
		parent = task.ID(by.TaskID)
		w.AddedBy = worktree.AddedBy{Kind: by.Kind, TaskID: by.TaskID, Pane: by.Pane}
	}
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	// Before the task, so a taken name is refused as that first.
	if taken, err := worktree.Recorded(tx, w.Repo, w.Name); err != nil {
		return err
	} else if taken {
		return fmt.Errorf("worktree '%s' already exists", w.Qualified())
	}
	taskID, newTask, err := task.CreateInTask(tx, w.Name, folder, w.CreatedAt, parent)
	if err != nil {
		return err
	}
	if by.Kind == actor.Agent && taskID != checked && (checked != "" || !newTask) {
		return fmt.Errorf("task '%s' isn't the one wisp checked: it was made or replaced meanwhile; run wisp add again", w.Name)
	}
	row := w.WorktreeRow()
	if err := worktree.Insert(tx, &row); err != nil {
		return err
	}
	if err := taskmembers.Add(tx, taskID, row.ID); err != nil {
		return err
	}
	if newTask {
		if _, err := session.Create(tx, taskID.Qid(), w.Name); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	w.ID, w.TaskID, w.TaskName, w.Folder, w.InTask = row.ID, taskID, w.Name, folder, true
	return nil
}

// addTask is wisp add: a task folder holding a worktree of each repo, one
// session named after the task with the agent at the task folder and each
// repo's windows, and each repo's setup in its own window, side by side.
// Repos already in the task are skipped, so this also adds a repo to a
// task, running or not.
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
	agent := isAgent()
	if agent {
		opt.NoAttach = true // an agent's add never takes over your screen
	}

	var members []*task.Worktree
	newTask := false
	var checked task.ID // the task the scope table allowed; none for a new one
	if t, err := findTask(st, name); err != nil {
		return err
	} else if t != nil {
		// An agent adds to its own task or a sub task, or starts one:
		// adding to another would change someone else's work, or resume it.
		if err := refuseAgent(by, "task", "add-repo", policycheck.Facts{Task: string(t.ID)}); err != nil {
			return err
		}
		checked = t.ID
		if opt.Brief != "" {
			return errs.New(errs.Usage, "--brief is only for a new task")
		}
		tg, err := taskTarget(st, t)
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

	current := repopkg.MainCheckout(".")
	var memberRepos []string
	for _, m := range members {
		if worktree.IsWorktree(m.Path) {
			if dir := repopkg.MainCheckout(m.Path); dir != "" && !slices.Contains(memberRepos, dir) {
				memberRepos = append(memberRepos, dir)
			}
		}
	}
	known := map[string]string{}
	if all, err := task.List(st); err == nil {
		for _, w := range all {
			if _, ok := known[w.RepoName]; !ok && worktree.IsWorktree(w.Path) {
				if dir := repopkg.MainCheckout(w.Path); dir != "" {
					known[w.RepoName] = dir
				}
			}
		}
	}

	// Every repo is found and checked before anything is made.
	var added []*task.Worktree
	dirs := map[*task.Worktree]string{}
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
		w := &task.Worktree{
			Name: name, Repo: repopkg.Of(dir), RepoName: repo, Path: filepath.Join(folder, repo),
			CreatedAt: time.Now().UTC(), TaskName: name, Folder: folder, InTask: true,
		}
		// The repo's worktree of the same name from the old layout holds
		// the branch; it joins the task when wisp migrate moves it. A record
		// already in this task is another add's that got there first, after
		// the task's repos were read: the repo is in the task.
		if existing, _ := task.Resolve(st, w.Qualified(), ""); existing != nil {
			if existing.InTask && existing.Folder == folder {
				fmt.Printf("wisp: %s is already in %s\n", repo, name)
				continue
			}
			return errs.New(errs.Conflict, "%s is in the old layout: run wisp migrate first", w.Qualified())
		}
		if exists(w.Path) {
			return errs.New(errs.Conflict, "%s already exists", w.Path)
		}
		added = append(added, w)
		dirs[w] = dir
	}
	for _, w := range added {
		dir := dirs[w]
		// The record comes before the worktree: a record that can't be
		// saved then leaves no worktree or branch behind, and once both
		// exist, wisp remove can clean up after any later step that fails.
		// If the worktree can't be made, the record goes again, so none
		// points at nothing, and so does a task folder left empty.
		if err := addRecords(st, w, folder, by, checked); err != nil {
			return err
		}
		checked = w.TaskID // the next repo joins the task this one is in
		if err := os.MkdirAll(folder, 0o755); err != nil {
			if derr := deleteRecords(st, w); derr != nil {
				return errs.New(errs.Internal, "%w (and removing its record failed: %w)", err, derr)
			}
			return err
		}
		if err := worktree.CreateIn(dir, w.Path, name, baseRef); err != nil {
			if derr := deleteRecords(st, w); derr != nil {
				return errs.New(errs.Internal, "creating the %s worktree: %w (and removing its record failed: %w)", w.RepoName, err, derr)
			}
			_ = os.Remove(folder) // only when empty
			return errs.New(errs.Internal, "creating the %s worktree: %w", w.RepoName, err)
		}
		// Recorded once the worktree is there: a failure before it
		// leaves no task or worktree behind.
		if newTask {
			recordEvent(st, by, eventlog.Event{Kind: eventlog.TaskCreated, Task: name, TaskID: w.TaskID.Qid()})
			newTask = false
		}
		recordEvent(st, by, eventlog.Event{Kind: eventlog.WorktreeAdded, Task: name, TaskID: w.TaskID.Qid(), Repo: w.RepoName})
		members = append(members, w)
	}
	if opt.Brief != "" && len(added) > 0 {
		if err := os.WriteFile(filepath.Join(folder, "BRIEF.md"), []byte(briefText), 0o644); err != nil {
			return err
		}
		if opt.About == "" {
			opt.About = briefOutcome(briefText)
		}
	}
	if opt.About != "" && len(members) > 0 {
		if err := setAbout(st, &task.Task{ID: members[0].TaskID, Name: name}, opt.About); err != nil {
			return err
		}
	}
	if len(added) == 0 && tmux.SessionExists(name) {
		return nil
	}
	writeTaskSettings(cfg, folder)
	linkTaskSkills(folder, members, true)

	isAdded := map[*task.Worktree]bool{}
	for _, w := range added {
		isAdded[w] = true
	}
	var old []*task.Worktree
	for _, m := range members {
		if !isAdded[m] {
			old = append(old, m)
		}
	}
	if agent && len(old) > 0 && !tmux.SessionExists(name) {
		// The agent's session stopped while this ran, as when the user
		// archives the task. An agent's add doesn't bring it back; the new
		// worktree is kept, archived when the task is. Archived is read
		// again, over the worktrees the task had before this add.
		isOld := map[worktree.ID]bool{}
		for _, w := range old {
			isOld[w.ID] = true
		}
		archived := false
		if all, err := task.List(st); err == nil {
			var rows []worktree.Worktree
			for _, w := range all {
				if isOld[w.ID] {
					rows = append(rows, w.WorktreeRow())
				}
			}
			archived = task.Archived(rows)
		}
		what := "its session stopped meanwhile"
		if archived {
			if err := setTaskArchived(st, old[0].TaskID, true); err != nil {
				return err
			}
			what = "it was archived meanwhile, and the new worktree is archived with it"
		}
		for _, w := range added {
			// Record a setup that never ran, so resume sets it up.
			if _, err := beginSetup(st, cfg, w); err != nil {
				return err
			}
			fmt.Printf("wisp: added %s, but %s; the user's wisp resume %s brings the task back\n", w.Address(), what, name)
		}
		return nil
	}
	fresh := !tmux.SessionExists(name) && len(old) == 0
	if !tmux.SessionExists(name) && len(old) > 0 {
		// A stopped task comes back as it was before the new repo joins.
		// Archiving applies to the whole task, so a task brought back is
		// no longer archived, as wisp resume does.
		if err := setTaskArchived(st, old[0].TaskID, false); err != nil {
			return err
		}
		recordEvent(st, by, eventlog.Event{Kind: eventlog.TaskResumed, Task: name, TaskID: old[0].TaskID.Qid()})
		snap, _ := snapshot.Get(st, old[0].TaskID.Qid())
		starts, err := buildSession(st, cfg, old, snap, loadRecords(st, []string{string(old[0].TaskID)}))
		if err != nil {
			return err
		}
		startAgents(st, starts, &summary{})
	}
	// Setup begins before the windows, so wait_for_setup windows wait.
	runs := map[*task.Worktree]int64{}
	for _, w := range added {
		run, err := beginSetup(st, cfg, w)
		if err != nil {
			return err
		}
		runs[w] = run
	}
	hasRun := func(w *task.Worktree) bool { return runs[w] != 0 }
	if fresh {
		specs := taskWindows(cfg, members, process.Self(), hasRun)
		if opt.Brief != "" && !withBrief(specs, cfg.Restore.Allow, filepath.Join(folder, "BRIEF.md")) {
			fmt.Println("wisp: no agent window in the config to start on the brief; BRIEF.md is in the task folder")
		}
		number, err := taskNumber(st, members[0].TaskID, name)
		if err != nil {
			return err
		}
		if err := openWindows(name, members[0].TaskID, sessionEnv(number), specs); err != nil {
			return err
		}
		if err := setSessionTag(name, members[0].TaskID); err != nil {
			return err
		}
	} else {
		for _, w := range added {
			if err := openWindows(name, w.TaskID, nil, repoWindows(cfg, w, process.Self(), hasRun(w))); err != nil {
				return err
			}
		}
	}
	tagPanes(st, name)
	for _, w := range added {
		if runs[w] != 0 {
			if err := openSetupWindow(w, runs[w]); err != nil {
				return err
			}
		}
	}
	if agent {
		tellAgent(added, runs)
	}
	if opt.NoAttach {
		return nil
	}
	if err := tmux.AttachOrSwitch(name); err != nil {
		return errs.New(errs.Internal, "failed to attach to tmux session: %w", err)
	}
	return nil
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
func writeTaskSettings(cfg *config.Config, folder string) {
	var base []byte
	if p := cfg.Task.Settings; p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintf(os.Stderr, "wisp: warning: [task] settings: %v; the task's settings have only the hook router\n", err)
		}
		base = b
	}
	data, err := taskhook.TaskSettings(base, process.Self())
	if err != nil && base != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: [task] settings %s: %v; the task's settings have only the hook router\n", cfg.Task.Settings, err)
		data, err = taskhook.TaskSettings(nil, process.Self())
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: the task's settings: %v\n", err)
		return
	}
	path := filepath.Join(folder, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: writing %s: %v\n", path, err)
		return
	}
	// Written beside it and renamed over it: a rename replaces a link
	// itself, and Claude Code never reads half a file.
	tmp := path + ".wisp-tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: writing %s: %v\n", path, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		fmt.Fprintf(os.Stderr, "wisp: warning: writing %s: %v\n", path, err)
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
