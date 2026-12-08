package command

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"wisp/config"
	"wisp/session"
	"wisp/store"
	"wisp/tmux"
	"wisp/workspace"
	"wisp/worktree"
)

// winSpec is one window to open: its name, folder and command.
type winSpec struct{ name, dir, cmd string }

// taskWindows lays out a task's session: each agent window once, at the
// task folder, so one Claude works across the repos; every other window
// once per repo, named repo:window, in that repo's worktree.
func taskWindows(cfg *config.Config, members []*workspace.Workspace, exePath string, hasSetup func(*workspace.Workspace) bool) []winSpec {
	var out []winSpec
	for _, win := range cfg.Windows {
		if isAgent(win.Command, cfg.Restore.Allow) {
			out = append(out, winSpec{win.Name, members[0].Folder, win.Command})
		}
	}
	for _, w := range members {
		out = append(out, repoWindows(cfg, w, exePath, hasSetup(w))...)
	}
	return out
}

// repoWindows are one repo's windows in a task.
func repoWindows(cfg *config.Config, w *workspace.Workspace, exePath string, hasSetup bool) []winSpec {
	var out []winSpec
	for _, win := range cfg.Windows {
		if isAgent(win.Command, cfg.Restore.Allow) {
			continue
		}
		out = append(out, winSpec{w.RepoName + ":" + win.Name, w.WorktreePath, waitWrap(win, w, exePath, hasSetup)})
	}
	return out
}

// waitWrap holds a wait_for_setup window's command until setup succeeds.
func waitWrap(win config.Window, w *workspace.Workspace, exePath string, hasSetup bool) string {
	if hasSetup && win.WaitForSetup && win.Command != "" {
		return shellQuote(exePath) + " setup --wait " + shellQuote(w.Qualified()) + " && " + win.Command
	}
	return win.Command
}

// isAgent reports whether a window's command starts an agent.
func isAgent(command string, allow []string) bool {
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

// setupWindowName is the window a workspace's setup runs in: setup, or
// repo:setup in a task, where each repo's runs side by side.
func setupWindowName(w *workspace.Workspace) string {
	if w.InTask {
		return w.RepoName + ":setup"
	}
	return setupWindow
}

func isSetupWindow(name string) bool {
	return name == setupWindow || strings.HasSuffix(name, ":"+setupWindow)
}

// windowOwner finds the task member a repo:window belongs to, and the
// window's name in the config; nil for the task's own windows.
func windowOwner(name string, members []*workspace.Workspace) (*workspace.Workspace, string) {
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
// like backend:server read as targets.
func openWindows(session, id string, env map[string]string, specs []winSpec) error {
	for i, s := range specs {
		var out string
		var err error
		if i == 0 && !tmux.SessionExists(session) {
			args := []string{"new-session", "-d", "-P", "-F", "#{pane_id}", "-s", session, "-n", s.name, "-c", s.dir}
			args = append(args, tmux.EnvArgs(env)...)
			out, err = tmux.Output(append(args, tmux.TagArgs(session, id)...)...)
		} else {
			out, err = tmux.Output("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", tmux.SessionTarget(session), "-n", s.name, "-c", s.dir)
		}
		if err != nil {
			return fmt.Errorf("opening %s in %s: %v", s.name, session, err)
		}
		if s.cmd != "" {
			runIn(out, s.cmd)
		}
	}
	return nil
}

// findRepo finds a repo's main checkout from its short name: the repo
// you're in, a folder of that name beside it, or the repo of a recorded
// workspace. known maps short names to main checkouts from the records.
func findRepo(name, current string, known map[string]string, isRepo func(string) bool) (string, error) {
	if current != "" {
		if filepath.Base(current) == name {
			return current, nil
		}
		if p := filepath.Join(filepath.Dir(current), name); isRepo(p) {
			return p, nil
		}
	}
	if p, ok := known[name]; ok && isRepo(p) {
		return p, nil
	}
	return "", fmt.Errorf("can't find the %s repo: run wisp add from it or from a repo beside it", name)
}

// addTask is `wisp add <name> --repos a,b`: a task folder holding a worktree
// of each repo, one session with the agent at the task folder and each
// repo's windows, and each repo's setup in its own window, side by side.
// Repos already in the task are skipped, so this also adds a repo to a
// task, running or not.
func addTask(name string, repos []string, baseRef string, noAttach bool) {
	if err := workspace.ValidateName(name); err != nil {
		fatal("%v", err)
	}
	st := openStore()
	defer st.Close()
	cfg := loadConfig()
	startPurge(cfg) // finishes deletions a remove left unfinished
	if baseRef == "" {
		baseRef = cfg.DefaultBaseRef
	}
	folder := filepath.Join(cfg.WorktreeDir, name)
	if err := refuseRepoName(st, name, repos); err != nil {
		fatal("%v", err)
	}

	var members []*workspace.Workspace
	if ws, err := workspace.ResolveSession(st, name, ""); err == nil && ws[0].InTask && ws[0].Session == name {
		members = ws
	} else if exists(folder) {
		fatal("%s exists and isn't a task's folder", folder)
	}
	inTask := map[string]bool{}
	for _, m := range members {
		inTask[m.RepoName] = true
	}

	current := mainCheckout(".")
	known := map[string]string{}
	if all, err := workspace.List(st); err == nil {
		for _, w := range all {
			if _, ok := known[w.RepoName]; !ok && worktree.IsWorktree(w.WorktreePath) {
				if dir := mainCheckout(w.WorktreePath); dir != "" {
					known[w.RepoName] = dir
				}
			}
		}
	}

	// Every repo is found and checked before anything is made.
	var added []*workspace.Workspace
	dirs := map[*workspace.Workspace]string{}
	for _, repo := range repos {
		if inTask[repo] {
			fmt.Printf("wisp: %s is already in %s\n", repo, name)
			continue
		}
		inTask[repo] = true
		dir, err := findRepo(repo, current, known, worktree.IsWorktree)
		if err != nil {
			fatal("%v", err)
		}
		w := &workspace.Workspace{
			Name: name, Repo: repoOf(dir), RepoName: repo, WorktreePath: filepath.Join(folder, repo),
			CreatedAt: time.Now().UTC(), Session: name, Folder: folder, InTask: true,
		}
		if existing, _ := workspace.Resolve(st, w.Qualified(), ""); existing != nil {
			fatal("%s already exists on its own; a task needs its own worktree of each repo", w.Qualified())
		}
		if exists(w.WorktreePath) {
			fatal("%s already exists", w.WorktreePath)
		}
		added = append(added, w)
		dirs[w] = dir
	}
	for _, w := range added {
		dir := dirs[w]
		env, hooks := setupEnv(cfg, w), cfg.RepoHooks(w.Repo)
		if err := runHooks("before-workspace-create", cfg, hooks, dir, env); err != nil {
			fatal("%v", err)
		}
		if err := os.MkdirAll(folder, 0o755); err != nil {
			fatal("%v", err)
		}
		if err := worktree.CreateIn(dir, w.WorktreePath, name, baseRef); err != nil {
			fatal("creating the %s worktree: %v", w.RepoName, err)
		}
		if err := workspace.CreateInTask(st, w, folder); err != nil {
			fatal("%v", err)
		}
		if err := runHooks("after-worktree-create", cfg, hooks, w.WorktreePath, env); err != nil {
			fatal("%v", err)
		}
		members = append(members, w)
	}
	if len(added) == 0 && tmux.SessionExists(name) {
		return
	}
	linkClaudeSettings(cfg, folder)

	isAdded := map[*workspace.Workspace]bool{}
	for _, w := range added {
		isAdded[w] = true
	}
	var old []*workspace.Workspace
	for _, m := range members {
		if !isAdded[m] {
			old = append(old, m)
		}
	}
	fresh := !tmux.SessionExists(name) && len(old) == 0
	if !tmux.SessionExists(name) && len(old) > 0 {
		// A stopped task comes back as it was before the new repo joins.
		// Archiving applies to the whole task, so a task brought back is
		// no longer archived, as wisp resume does.
		if err := workspace.SetArchived(st, old[0].SessionID, false); err != nil {
			fatal("%v", err)
		}
		row, _ := session.Get(st, old[0].SessionID)
		starts, err := buildSession(st, cfg, old, row.Snapshot, loadRecords(st, []string{old[0].SessionID}))
		if err != nil {
			fatal("%v", err)
		}
		startAgents(st, starts, &summary{})
	}
	if fresh {
		for _, w := range added {
			if err := runHooks("before-session-create", cfg, cfg.RepoHooks(w.Repo), w.WorktreePath, setupEnv(cfg, w)); err != nil {
				fatal("%v", err)
			}
		}
	}

	// Setup begins before the windows, so wait_for_setup windows wait.
	runs := map[*workspace.Workspace]int64{}
	for _, w := range added {
		runs[w] = beginSetup(st, cfg, w)
	}
	hasRun := func(w *workspace.Workspace) bool { return runs[w] != 0 }
	if fresh {
		if err := openWindows(name, members[0].SessionID, sessionEnv(members), taskWindows(cfg, members, exe(), hasRun)); err != nil {
			fatal("%v", err)
		}
		if err := tmux.SetSessionOption(name, "@ws_session", members[0].SessionID); err != nil {
			fatal("%v", err)
		}
	} else {
		for _, w := range added {
			if err := openWindows(name, w.SessionID, nil, repoWindows(cfg, w, exe(), hasRun(w))); err != nil {
				fatal("%v", err)
			}
		}
	}
	tagPanes(st, name)
	for _, w := range added {
		if runs[w] != 0 {
			if err := openSetupWindow(w, runs[w]); err != nil {
				fatal("%v", err)
			}
		}
	}
	for _, w := range added {
		env, hooks := setupEnv(cfg, w), cfg.RepoHooks(w.Repo)
		if fresh {
			if err := runHooks("after-session-create", cfg, hooks, w.WorktreePath, env); err != nil {
				fatal("%v", err)
			}
		}
		if err := runHooks("after-workspace-create", cfg, hooks, w.WorktreePath, env); err != nil {
			fatal("%v", err)
		}
	}
	if noAttach {
		return
	}
	if err := tmux.AttachOrSwitch(name); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}

// linkClaudeSettings links the configured Claude settings into a task
// folder, so a Claude started there keeps the repos' guardrails.
func linkClaudeSettings(cfg *config.Config, folder string) {
	target := cfg.Task.ClaudeSettings
	if target == "" {
		return
	}
	if !exists(target) {
		fmt.Fprintf(os.Stderr, "wisp: warning: [task] claude_settings %s doesn't exist; not linked\n", target)
		return
	}
	link := filepath.Join(folder, ".claude", "settings.json")
	if _, err := os.Lstat(link); err == nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err == nil {
		if err := os.Symlink(target, link); err != nil {
			fmt.Fprintf(os.Stderr, "wisp: warning: linking %s: %v\n", link, err)
		}
	}
}

// refuseRepoName keeps a task from being named like a repo: a repo's lone
// workspaces live in worktree_dir/<repo>, which would be the task's folder
// too, and removing the task would take them with it.
func refuseRepoName(st *store.Store, name string, repos []string) error {
	taken := slices.Contains(repos, name)
	if all, err := workspace.List(st); err == nil {
		for _, w := range all {
			taken = taken || w.RepoName == name
		}
	}
	if taken {
		return fmt.Errorf("%s is a repo's name, and its workspaces' folder; name the task something else", name)
	}
	return nil
}

// refuseTaskFolder is refuseRepoName the other way round: a lone
// workspace's repo folder mustn't be a task's folder, where its worktree
// could land on (and adopt) a task member's.
func refuseTaskFolder(st *store.Store, repoFolder string) error {
	all, err := workspace.List(st)
	if err != nil {
		return err
	}
	for _, w := range all {
		if w.InTask && w.Folder == repoFolder {
			return fmt.Errorf("%s is task %s's folder; a repo named %s can't keep workspaces there", repoFolder, w.Session, filepath.Base(repoFolder))
		}
	}
	return nil
}
