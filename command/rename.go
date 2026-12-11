package command

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"wisp/config"
	"wisp/lib/common/errs"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-setup/ports"
	taskmembers "wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

const renameUsage = "usage: wisp rename <old> <new> [--branch]"

// RunRename is `wisp rename <task> <new> [--branch]`: it moves a task's
// folder and renames its records and session, and
// with --branch its branch too. Every collision is checked before anything
// changes. The session must be stopped: its agents and servers hold the
// old paths. The after-worktree-rename hook gets WISP_OLD_NAME, to rename
// what's named after the task, such as its database.
func RunRename(args []string) error {
	args, branch := takeFlag(args, "--branch")
	if len(args) != 2 {
		return errs.UsageText(renameUsage)
	}
	oldName, newName := args[0], args[1]
	if err := task.ValidateName(newName); err != nil {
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
	t, err := lookupChange(st, cfg, oldName)
	if err != nil {
		return err
	}
	if err := refuseAgent(currentActor(st), "task", "rename", policycheck.Facts{Task: string(t.Task.ID)}); err != nil {
		return err
	}
	if t.Worktree != nil {
		return errs.New(errs.Usage, "a task is renamed whole; wisp rename %s <new> renames it", t.Task.Name)
	}
	members := t.Members
	first := members[0]
	oldName = first.Name
	if newName == oldName {
		return errs.New(errs.Conflict, "%s is already called %s", first.SessionName(), newName)
	}

	session := first.SessionName()
	if tmux.SessionExists(session) {
		return errs.New(errs.Conflict, "%s is running, and its agents and servers hold the old paths. Stop it first with wisp archive %s; wisp resume %s brings it back after the rename",
			session, oldName, newName)
	}

	newSession := newName
	if !first.InTask {
		newSession = first.RepoName + "/" + newName
	}
	oldFolder, newFolder := renamedFolder(first, newName)

	// Every collision, before anything changes.
	conflicts := task.RenameConflicts(st, members, newName, newSession)
	if first.InTask {
		if err := refuseRepoName(st, newName, nil); err != nil {
			conflicts = append(conflicts, err.Error())
		}
	}
	if _, err := os.Lstat(newFolder); err == nil {
		conflicts = append(conflicts, newFolder+" already exists")
	}
	if tmux.SessionExists(newSession) {
		conflicts = append(conflicts, "a tmux session called "+newSession+" is running")
	}
	type move struct {
		w            *task.Worktree
		repoDir, to  string
		renameBranch bool
	}
	var moves []move
	for _, m := range members {
		mv := move{w: m, to: task.MovePath(m.Path, oldFolder, newFolder)}
		if worktree.IsWorktree(m.Path) {
			mv.repoDir = repo.MainCheckout(m.Path)
		}
		if branch && mv.repoDir != "" {
			switch b := worktree.Branch(m.Path); {
			case b != oldName:
				fmt.Fprintf(os.Stderr, "wisp: %s's branch is %s, not %s; it keeps it\n", m.Qualified(), b, oldName)
			case gitRefExists(mv.repoDir, "refs/heads/"+newName):
				conflicts = append(conflicts, fmt.Sprintf("%s already has a branch %s", m.RepoName, newName))
			default:
				mv.renameBranch = true
			}
		}
		moves = append(moves, mv)
	}
	if len(conflicts) > 0 {
		return errs.New(errs.Conflict, "can't rename %s to %s:\n  %s", session, newName, strings.Join(conflicts, "\n  "))
	}

	// Move the folder, then tell git where each worktree went.
	moved := false
	if _, err := os.Stat(oldFolder); err == nil {
		if err := os.Rename(oldFolder, newFolder); err != nil {
			return errs.New(errs.Internal, "moving %s: %w", oldFolder, err)
		}
		moved = true
		for _, mv := range moves {
			if mv.repoDir == "" {
				continue
			}
			if out, err := git.WorktreeRepair(mv.repoDir, mv.to); err != nil {
				stuck := moveFolderBack(newFolder, oldFolder)
				for _, back := range moves {
					if back.repoDir != "" {
						_, _ = git.WorktreeRepair(back.repoDir, back.w.Path) // best-effort: the error returned below is the one that matters
					}
				}
				if stuck != "" {
					return errs.New(errs.Internal, "git couldn't follow the move of %s: %s; %s", mv.w.Qualified(), strings.TrimSpace(string(out)), stuck)
				}
				return errs.New(errs.Internal, "git couldn't follow the move of %s, so it's back where it was: %s", mv.w.Qualified(), strings.TrimSpace(string(out)))
			}
		}
	}

	transcripts, _ := conversation.TranscriptsOf(st.DB, first.TaskID.Qid()) // best effort: with none read, no folder is linked
	if err := renameRecords(st, first.TaskID, newName, newSession, oldFolder, newFolder); err != nil {
		if moved {
			stuck := moveFolderBack(newFolder, oldFolder)
			for _, mv := range moves {
				if mv.repoDir != "" {
					_, _ = git.WorktreeRepair(mv.repoDir, mv.w.Path) // best-effort: the error returned below is the one that matters
				}
			}
			if stuck != "" {
				return errs.New(errs.Internal, "renaming the records: %w; %s", err, stuck)
			}
		}
		return errs.New(errs.Internal, "renaming the records: %w", err)
	}
	recordEvent(st, currentActor(st), eventlog.Event{Kind: eventlog.TaskRenamed, Task: newSession, TaskID: first.TaskID.Qid(),
		Detail: map[string]any{"from": session, "to": newSession}})
	fmt.Printf("wisp: renamed %s to %s\n", session, newSession)

	for _, mv := range moves {
		if !mv.renameBranch {
			continue
		}
		if out, err := git.RenameBranch(mv.to, oldName, newName); err != nil {
			msg, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
			fmt.Fprintf(os.Stderr, "wisp: kept %s's branch %s: %s\n", mv.w.RepoName, oldName, msg)
		} else {
			fmt.Printf("wisp: renamed %s's branch to %s\n", mv.w.RepoName, newName)
		}
	}

	linkClaudeProjects(transcripts, oldFolder, newFolder)

	renamed, _ := task.Members(st, first.TaskID)
	number, err := ports.Number(st.DB, first.TaskID.Qid())
	logErr("reading the task's number for its rename hooks", err)
	for _, w := range renamed {
		env := setupEnv(cfg, w, number)
		env.OldName = oldName
		if err := runHooks("after-worktree-rename", cfg, cfg.RepoHooks(w.Repo), w.Path, env); err != nil {
			fmt.Fprintf(os.Stderr, "wisp: warning: %s: %v\n", w.Qualified(), err)
		}
	}
	fmt.Printf("wisp: bring it back with wisp resume %s\n", newName)
	return nil
}

// renameRecords renames a task's records in one transaction: its
// worktrees' names and paths (worktree), its name and folder (task), its
// session's tmux name (session), its snapshot's pane folders (snapshot)
// and its agents' resume folders (agent). The task and its session both
// take newTaskName. A failure in any part leaves them all as they were.
func renameRecords(st *sqlite.Store, taskID task.ID, newName, newTaskName, oldFolder, newFolder string) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed

	if err := moveMembers(tx, taskID, func(w worktree.Worktree) (string, string) {
		return newName, task.MovePath(w.Path, oldFolder, newFolder)
	}); err != nil {
		return err
	}
	if err := task.Rename(tx, taskID, newTaskName, newFolder); err != nil {
		return err
	}
	if err := session.Rename(tx, taskID.Qid(), newTaskName); err != nil {
		return err
	}
	move := func(p string) string { return task.MovePath(p, oldFolder, newFolder) }
	if _, err := snapshot.MoveDirs(tx, taskID.Qid(), func(dir string, _ bool) string { return move(dir) }, nil, nil); err != nil {
		return err
	}
	if err := agent.MoveResumeDirs(tx, taskID.Qid(), func(cwd string, _ pane.ID) string { return move(cwd) }); err != nil {
		return err
	}
	return tx.Commit()
}

// moveMembers gives each of a task's worktrees the name and path to says,
// in the caller's transaction.
func moveMembers(tx sqlite.Tx, taskID task.ID, to func(worktree.Worktree) (name, path string)) error {
	ids, err := taskmembers.WorktreesOf(tx, taskID)
	if err != nil {
		return err
	}
	rows, err := worktree.ForIDs(tx, ids)
	if err != nil {
		return err
	}
	for _, w := range rows {
		name, path := to(w)
		if err := worktree.SetPlace(tx, w.ID, name, path); err != nil {
			return err
		}
	}
	return nil
}

// renamedFolder is the session's folder now and after the rename: the task
// folder, or a lone worktree's folder, beside where it is.
func renamedFolder(w *task.Worktree, newName string) (string, string) {
	old := w.Folder
	if old == "" {
		old = w.Path
	}
	return old, filepath.Join(filepath.Dir(old), newName)
}

func gitRefExists(repoDir, ref string) bool {
	return git.ShowRefExists(repoDir, ref)
}

// linkClaudeProjects links each conversation's project folder, for a
// conversation started inside oldFolder, under the name Claude Code gives
// the same place inside newFolder: Claude finds a conversation by the
// folder it started in, so resume still finds it after the move. A link
// already there is left as it is.
func linkClaudeProjects(transcripts []string, oldFolder, newFolder string) {
	for _, t := range transcripts {
		link, target, ok := claudeProjectLink(t, oldFolder, newFolder)
		if !ok {
			continue
		}
		if _, err := os.Lstat(link); err == nil {
			continue
		}
		if err := os.Symlink(filepath.Base(target), link); err != nil {
			fmt.Fprintf(os.Stderr, "wisp: warning: linking Claude's conversations in %s: %v\n", target, err)
		}
	}
}

// claudeFolderName is how Claude Code names a directory's project folder
// under ~/.claude/projects: anything but a letter or digit becomes -.
var notAlnum = regexp.MustCompile(`[^a-zA-Z0-9]`)

func claudeFolderName(dir string) string { return notAlnum.ReplaceAllString(dir, "-") }

// claudeProjectLink is the project folder a conversation started inside
// oldFolder needs after the move (link), and the folder it points to
// (target). ok is false for a conversation started elsewhere.
func claudeProjectLink(transcriptPath, oldFolder, newFolder string) (link, target string, ok bool) {
	target = filepath.Dir(transcriptPath)
	name, prefix := filepath.Base(target), claudeFolderName(oldFolder)
	rest, found := strings.CutPrefix(name, prefix)
	if !found || (rest != "" && !strings.HasPrefix(rest, "-")) {
		return "", "", false
	}
	return filepath.Join(filepath.Dir(target), claudeFolderName(newFolder)+rest), target, true
}

// moveFolderBack undoes a folder move after a later step failed. It
// returns "" when the folder is back, else what to tell the user: the
// folder is still at newFolder and the records say oldFolder.
func moveFolderBack(newFolder, oldFolder string) string {
	if err := os.Rename(newFolder, oldFolder); err != nil {
		return fmt.Sprintf("it couldn't be moved back either (%v): the folder is still at %s, move it to %s by hand", err, newFolder, oldFolder)
	}
	return ""
}

func runHooks(event string, cfg *config.Config, repoHooks map[string][]string, dir string, env scripts.Env) error {
	global, repo := scripts.Resolve(event, cfg.Hooks, repoHooks)
	return scripts.Run(event, global, repo, dir, env)
}
