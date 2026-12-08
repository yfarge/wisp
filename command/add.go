// command/add.go
package command

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wisp/config"
	"wisp/hook"
	"wisp/log"
	"wisp/tmux"
	"wisp/workspace"
	"wisp/worktree"
)

func RunAdd(args []string) {
	args, noAttach := takeFlag(args, "--no-attach")
	var repos []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--repos" && i+1 < len(args) {
			for _, r := range strings.Split(args[i+1], ",") {
				if r = strings.TrimSpace(r); r != "" {
					repos = append(repos, r)
				}
			}
			args = append(args[:i], args[i+2:]...)
			i--
		}
	}
	if len(args) < 1 || len(args) > 2 {
		fmt.Fprintln(os.Stderr, "usage: wisp add <name> [base-ref] [--repos a,b] [--no-attach]")
		os.Exit(1)
	}

	name := args[0]
	baseRef := ""
	if len(args) >= 2 {
		baseRef = args[1]
	}
	if len(repos) > 0 {
		addTask(name, repos, baseRef, noAttach)
		return
	}
	// The repo you're in joins a task of this name, if there is one.
	if repoName, err := config.DetectRepoName(); err == nil {
		st := openStore()
		ws, err := workspace.ResolveSession(st, name, "")
		st.Close()
		if err == nil && ws[0].InTask && ws[0].Session == name {
			addTask(name, []string{repoName}, baseRef, noAttach)
			return
		}
	}

	// Must be inside a git repo (spec: check this first)
	repoName, err := config.DetectRepoName()
	if err != nil {
		fatal("wisp add must be run from within a git repository")
	}

	// Validate workspace name
	if err := workspace.ValidateName(name); err != nil {
		fatal("%v", err)
	}

	st := openStore()
	defer st.Close()

	// Load config
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}
	startPurge(cfg) // finishes deletions a remove left unfinished

	// Resolve base ref: CLI arg > config default > HEAD
	if baseRef == "" {
		baseRef = cfg.DefaultBaseRef
	}

	// The repo's key, as tasks and the import make it: its origin, or with
	// none, its main checkout's folder. It also picks the per-repo hooks.
	repo := repoOf(".")

	// Compute worktree path
	wtPath, err := filepath.Abs(filepath.Join(cfg.WorktreeDir, repoName, name))
	if err != nil {
		fatal("failed to resolve worktree path: %v", err)
	}

	if err := refuseTaskFolder(st, filepath.Dir(wtPath)); err != nil {
		fatal("%v", err)
	}

	log.Debug("creating workspace", "name", name, "repo", repo, "worktree", wtPath)

	// Resolve per-repo hooks
	var repoHooks map[string][]string
	if repo != "" {
		if rc, ok := cfg.Repos[repo]; ok {
			repoHooks = rc.Hooks
		}
	}

	// Build workspace record early — used for SessionName() and saved early for cleanup on failure
	ws := &workspace.Workspace{
		Name:         name,
		Repo:         repo,
		RepoName:     repoName,
		WorktreePath: wtPath,
		CreatedAt:    time.Now().UTC(),
	}
	sessionName := ws.SessionName()

	// Check if workspace already exists
	if existing, _ := workspace.Resolve(st, ws.Qualified(), repoName); existing != nil {
		fatal("workspace '%s' already exists, use 'wisp resume %s' to reconnect", ws.Qualified(), ws.Qualified())
	}

	// Build hook env
	hookEnv := hook.Env{
		Name:         name,
		Repo:         repo,
		WorktreePath: wtPath,
		SessionName:  sessionName,
		Exec:         cfg.Exec,
	}

	// Fire before-workspace-create
	cwd, _ := os.Getwd()
	globalCmds, repoCmds := hook.Resolve("before-workspace-create", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, cwd, hookEnv); err != nil {
		fatal("%v", err)
	}

	// The record comes before the worktree: a record that can't be saved
	// then leaves no worktree or branch behind, and once both exist, wisp
	// remove can clean up after any later step that fails. If the worktree
	// can't be made, the record goes again, so none points at nothing.
	if err := workspace.Create(st, ws); err != nil {
		fatal("failed to save workspace record: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(wtPath), 0755); err != nil {
		workspace.Delete(st, ws)
		fatal("failed to create worktree parent: %v", err)
	}
	if err := worktree.Create(wtPath, name, baseRef); err != nil {
		workspace.Delete(st, ws)
		fatal("failed to create worktree: %v", err)
	}

	log.Debug("worktree created", "path", wtPath)

	// Fire after-worktree-create
	globalCmds, repoCmds = hook.Resolve("after-worktree-create", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, wtPath, hookEnv); err != nil {
		fatal("%v", err)
	}

	// Fire before-session-create
	globalCmds, repoCmds = hook.Resolve("before-session-create", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, wtPath, hookEnv); err != nil {
		fatal("%v", err)
	}

	// Open the session at once; setup runs in its own window.
	runID := beginSetup(st, cfg, ws)
	hookEnv.Number = ws.Number // taken by the first setup
	windows := sessionWindows(cfg, ws, exe(), runID != 0)
	if err := tmux.SetupSession(sessionName, wtPath, windows, sessionEnv([]*workspace.Workspace{ws}), ws.SessionID); err != nil {
		fatal("failed to create tmux session: %v", err)
	}
	if err := tmux.SetSessionOption(sessionName, "@ws_session", ws.SessionID); err != nil {
		fatal("%v", err)
	}
	tagPanes(st, sessionName)
	if runID != 0 {
		if err := openSetupWindow(ws, runID); err != nil {
			fatal("%v", err)
		}
	}

	// Fire after-session-create
	globalCmds, repoCmds = hook.Resolve("after-session-create", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, wtPath, hookEnv); err != nil {
		fatal("%v", err)
	}

	// Fire after-workspace-create
	globalCmds, repoCmds = hook.Resolve("after-workspace-create", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, wtPath, hookEnv); err != nil {
		fatal("%v", err)
	}

	// Attach/switch to session
	if noAttach {
		return
	}
	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}
