package command

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/rename"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git"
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
//
// Its checks run here. Then it plans the rename (rename.Plan), starts its
// run as you or the agent (startRun), which locks the task, and runs it
// here (runForeground). Until the records are renamed, a failure or a
// Ctrl-C undoes it: the folder goes back, and git is told.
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
	t, by, done, err := settledRename(st, cfg, oldName, newName)
	if err != nil {
		return err
	}
	if done {
		fmt.Printf("wisp: bring it back with wisp resume %s\n", newName)
		return nil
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
		if err := task.RefuseRepoName(st, newName, nil); err != nil {
			conflicts = append(conflicts, err.Error())
		}
	}
	if _, err := os.Lstat(newFolder); err == nil {
		conflicts = append(conflicts, newFolder+" already exists")
	}
	if tmux.SessionExists(newSession) {
		conflicts = append(conflicts, "a tmux session called "+newSession+" is running")
	}
	in := rename.Input{TaskID: first.TaskID, OldName: oldName, NewName: newName, NewSession: newSession,
		OldFolder: oldFolder, NewFolder: newFolder}
	for _, m := range members {
		mv := rename.Move{Worktree: m.ID, Repo: m.RepoName, From: m.Path, To: task.MovePath(m.Path, oldFolder, newFolder)}
		if worktree.IsWorktree(m.Path) {
			mv.RepoDir = repo.MainCheckout(context.Background(), m.Path)
		}
		if branch && mv.RepoDir != "" {
			switch b := worktree.Branch(m.Path); {
			case b != oldName:
				fmt.Fprintf(os.Stderr, "wisp: %s's branch is %s, not %s; it keeps it\n", m.Qualified(), b, oldName)
			case gitRefExists(mv.RepoDir, "refs/heads/"+newName):
				conflicts = append(conflicts, fmt.Sprintf("%s already has a branch %s", m.RepoName, newName))
			default:
				mv.RenameBranch = true
			}
		}
		in.Moves = append(in.Moves, mv)
	}
	if len(conflicts) > 0 {
		return errs.New(errs.Conflict, "can't rename %s to %s:\n  %s", session, newName, strings.Join(conflicts, "\n  "))
	}

	ctx := context.Background()
	r, err := startRun(ctx, st, cfg, by, run.Begin{Workflow: rename.Name, Plan: rename.Plan(in), LockKey: string(in.TaskID),
		TaskID: in.TaskID.Qid(), Task: session, Input: in})
	if err != nil {
		return err
	}
	e, err := newEngine(st, cfg, os.Stderr)
	if err != nil {
		return err
	}
	if _, err := runForeground(ctx, e, r.ID); err != nil {
		return err
	}
	fmt.Printf("wisp: bring it back with wisp resume %s\n", newName)
	return nil
}

// settledRename reads the task wisp rename <oldName> <newName> renames,
// and who asks, once no unfinished run holds it: a run cut short is finished
// first, and a parked or busy one is the error, as Start would meet it
// (Decisions 12, 14 and 29). The rename is planned from the task as it is
// after. done says the run it finished was a rename of the task to
// newName that completed: nothing is left to do. One it finished undoing
// renamed nothing, so the rename goes on.
func settledRename(st *sqlite.Store, cfg *config.Config, oldName, newName string) (t target, by actor.Actor, done bool, err error) {
	t, by, err = resolveRename(st, cfg, oldName)
	if err != nil {
		return t, by, false, err
	}
	h, err := meetTaskHolder(st, by, t.Task.ID)
	if err != nil || h == nil {
		return t, by, false, err
	}
	if h.Workflow == rename.Name {
		var in rename.Input
		if err := json.Unmarshal(h.Input, &in); err == nil && in.NewName == newName {
			done, err := completed(st, h)
			if err != nil || done {
				return t, by, done, err
			}
		}
	}
	t, by, err = resolveRename(st, cfg, oldName)
	return t, by, false, err
}

// resolveRename reads the task wisp rename <old> renames, and who asks,
// and checks the policy lets them. A task is renamed whole.
func resolveRename(st *sqlite.Store, cfg *config.Config, old string) (target, actor.Actor, error) {
	t, err := lookupChange(st, cfg, old)
	if err != nil {
		return target{}, actor.Actor{}, err
	}
	by := currentActor(st)
	if err := refuseAgent(by, "task", "rename", policycheck.Facts{Task: string(t.Task.ID)}); err != nil {
		return target{}, actor.Actor{}, err
	}
	if t.Worktree != nil {
		return target{}, actor.Actor{}, errs.New(errs.Usage, "a task is renamed whole; wisp rename %s <new> renames it", t.Task.Name)
	}
	return t, by, nil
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
	return git.ShowRefExists(context.Background(), repoDir, ref)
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
