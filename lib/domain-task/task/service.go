package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task/internal/db"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// The services wisp's workflows call. Each checks the policy first, as the
// caller ctx carries (actor.With), and refuses with no caller
// (check.ErrNoCaller).

// NewRecords is what an add records: a new task, or the worktrees it adds
// to one.
type NewRecords struct {
	TaskID       ID // planned; used when the task is new
	Name, Folder string
	Parent       ID
	Worktrees    []worktree.Worktree // with planned ids
	CreatedAt    time.Time
	Checked      ID // the task the scope table allowed; "" for a new task
}

// CreateRecords writes a task's records for an add in tx: the task when
// new, the worktrees and their members. The new task's session is
// domain-session's (session.CreateRecord), which the add writes in the
// same transaction.
//
// A new task gets r.TaskID and r.Parent;
// made says it was made. Each worktree keeps its planned id, and is added
// by the caller. It checks task/create for a new task, which the policy
// doesn't list, and task/add-repo on r.Checked to join one.
//
// An add's run locks the task it planned, so the add is refused, whoever
// asked, when the task of that name isn't r.Checked: one made, or removed
// and made again, since the add was planned. So is a worktree whose name
// is taken. Both are conflicts, and write nothing.
func CreateRecords(ctx context.Context, tx sqlite.Tx, r NewRecords) (made bool, err error) {
	if r.Checked == "" {
		err = check.Check(ctx, "task", "create", check.Facts{})
	} else {
		err = check.Check(ctx, "task", "add-repo", check.Facts{Task: string(r.Checked)})
	}
	if err != nil {
		return false, err
	}
	by := addedBy(ctx)
	// Before the task, so a taken name is refused as that first.
	for _, w := range r.Worktrees {
		if taken, err := worktree.Recorded(tx, w.Repo, w.Name); err != nil {
			return false, err
		} else if taken {
			return false, errs.New(errs.Conflict, "worktree '%s' already exists", w.Qualified())
		}
	}
	taskID, made, err := planned(tx, r)
	if err != nil {
		return false, err
	}
	for _, w := range r.Worktrees {
		w.AddedBy = by
		if err := worktree.Insert(tx, &w); err != nil {
			return false, err
		}
		if err := members.Add(tx, taskID, w.ID); err != nil {
			return false, err
		}
	}
	return made, nil
}

// planned is the task r's add planned for: r.Checked when it is still
// the task of that name, or a new one with r.TaskID when no task has the
// name and the add planned a new one.
func planned(tx sqlite.Tx, r NewRecords) (ID, bool, error) {
	found, err := db.New(tx).TaskNamed(background, r.Name)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if r.Checked != "" {
			return "", false, changedMeanwhile(r.Name)
		}
		if r.Parent != "" {
			ok, err := Exists(tx, r.Parent)
			if err != nil {
				return "", false, err
			}
			if !ok {
				return "", false, errs.New(errs.Conflict, "parent task %q doesn't exist", r.Parent)
			}
		}
		if err := db.New(tx).InsertTask(background, insertParams(r.TaskID, r.Name, r.Folder, r.CreatedAt, r.Parent)); err != nil {
			return "", false, err
		}
		return r.TaskID, true, nil
	case err != nil:
		return "", false, err
	case ID(found.ID) != r.Checked:
		return "", false, changedMeanwhile(r.Name)
	}
	ok, err := isTask(tx, r.Checked, found.Folder)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, errs.New(errs.Conflict, "a session called '%s' exists and isn't a task", r.Name)
	}
	return r.Checked, false, nil
}

func changedMeanwhile(name string) error {
	return errs.New(errs.Conflict, "task '%s' isn't the one wisp checked: it was made or replaced meanwhile; run wisp add again", name)
}

// addedBy is who a worktree the caller adds is added by: the user, or an
// agent with its task, pane and id.
func addedBy(ctx context.Context) worktree.AddedBy {
	a, _ := actor.From(ctx)
	if a.Kind == actor.Agent {
		return worktree.AddedBy{Kind: a.Kind, TaskID: a.TaskID, Pane: a.Pane, AgentID: a.AgentID}
	}
	return worktree.AddedBy{Kind: a.Kind}
}

// DeleteRecords deletes what CreateRecords wrote, in tx: the worktrees'
// rows and members, and the task too when taskToo (the add made it, or a
// remove takes its last worktrees). A worktree already gone is done, and
// so is a task. It checks
// worktree/remove on each worktree, as its record says who added it, so an
// agent may undo its own add to its own task; and task/remove on the task
// when taskToo. A worktree in another task, or a task that has worktrees
// besides these, is a conflict. The task's session is domain-session's
// (session.DeleteRecord), and its setup runs go with their worktrees.
func DeleteRecords(ctx context.Context, tx sqlite.Tx, taskID ID, worktrees []worktree.ID, taskToo bool) error {
	if _, ok := actor.From(ctx); !ok {
		return check.ErrNoCaller // even with nothing left to delete
	}
	rows, err := worktree.ForIDs(tx, worktrees)
	if err != nil {
		return err
	}
	for _, id := range worktrees {
		r, ok := rows[id]
		if !ok {
			continue
		}
		f := check.Facts{Task: string(taskID), Worktree: string(id), AddedByTask: r.AddedBy.TaskID}
		if err := check.Check(ctx, "worktree", "remove", f); err != nil {
			return err
		}
	}
	if taskToo {
		if err := check.Check(ctx, "task", "remove", check.Facts{Task: string(taskID)}); err != nil {
			return err
		}
	}
	for _, id := range worktrees {
		if _, ok := rows[id]; !ok {
			continue
		}
		in, err := members.TaskOf(tx, id)
		if err != nil {
			return err
		}
		if in != "" && in != taskID {
			return errs.New(errs.Conflict, "worktree %s is in another task now", rows[id].Qualified())
		}
		if err := members.Remove(tx, id); err != nil {
			return err
		}
		if err := worktree.DeleteRecord(ctx, tx, taskID.Qid(), rows[id]); err != nil {
			return err
		}
	}
	if !taskToo {
		return nil
	}
	left, err := members.WorktreesOf(tx, taskID)
	if err != nil {
		return err
	}
	if len(left) > 0 {
		return errs.New(errs.Conflict, "task %s has other worktrees now", taskID.DisplayID())
	}
	_, err = db.New(tx).DeleteTask(background, string(taskID))
	return err
}

// MakeFolder makes a task's folder at path, and its parents. made says
// it wasn't there before; a file there is a conflict. Starting a task is
// open to every caller: it checks task/create, which the policy doesn't
// list.
func MakeFolder(ctx context.Context, path string) (made bool, err error) {
	if err := check.Check(ctx, "task", "create", check.Facts{}); err != nil {
		return false, err
	}
	switch fi, err := os.Stat(path); {
	case err == nil && fi.IsDir():
		return false, nil
	case err == nil:
		return false, errs.New(errs.Conflict, "%s exists and isn't a folder", path)
	case !errors.Is(err, fs.ErrNotExist):
		return false, err
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return false, err
	}
	return true, nil
}

// RemoveFolderIfEmpty removes the task taskID's folder at path when it
// holds nothing; one gone already is done, and one that holds something is
// kept. It checks task/remove on the task.
func RemoveFolderIfEmpty(ctx context.Context, taskID ID, path string) error {
	if err := check.Check(ctx, "task", "remove", check.Facts{Task: string(taskID)}); err != nil {
		return err
	}
	entries, err := os.ReadDir(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case len(entries) > 0:
		return nil
	}
	return os.Remove(path)
}

// RemoveFolder deletes the task taskID's folder once its last worktree
// went: its worktrees are in the trash by then, so what's left is its
// .claude settings and whatever was made at its top. But when it holds a
// worktree that isn't the task's, only .claude and empty folders go, and a
// line on stderr says why: a git checkout two levels down at most, or one
// of others, every other record's worktree path. A folder gone already is
// done. It checks task/remove on the task.
//
// wisp deletes only inside root, the tasks folder (or the old root) that
// holds the folder: a folder anywhere else, or root itself, is left where
// it is, and a line on stderr says so.
func RemoveFolder(ctx context.Context, taskID ID, folder, root string, others []string) error {
	if err := check.Check(ctx, "task", "remove", check.Facts{Task: string(taskID)}); err != nil {
		return err
	}
	if !paths.Inside(folder, root) {
		fmt.Fprintf(stdio.Stderr(ctx), "wisp: left %s in place: it's outside %s\n", folder, root)
		return nil
	}
	if !holdsOtherWork(folder, others) {
		return os.RemoveAll(folder)
	}
	err := os.RemoveAll(filepath.Join(folder, ".claude"))
	removeEmptyDirs(folder)
	fmt.Fprintf(stdio.Stderr(ctx), "wisp: left %s: it holds a worktree that isn't the task's\n", folder)
	return err
}

// holdsOtherWork reports whether one of others lies in folder, or a git
// checkout does, two levels down at most.
func holdsOtherWork(folder string, others []string) bool {
	for _, p := range others {
		if paths.Inside(p, folder) {
			return true
		}
	}
	found := false
	_ = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil
		case d.Name() == ".git":
			found = true
			return filepath.SkipAll
		case d.IsDir() && strings.Count(strings.TrimPrefix(p, folder), string(filepath.Separator)) >= 2:
			return filepath.SkipDir
		}
		return nil
	})
	return found
}

// removeEmptyDirs removes the empty folders under dir, and dir if it ends
// up empty.
func removeEmptyDirs(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			removeEmptyDirs(filepath.Join(dir, e.Name()))
		}
	}
	_ = os.Remove(dir) // fails, as it should, unless it's empty
}

// SetAboutIn sets the task id's outcome line in tx, empty clearing it, and
// gives the line it had. It checks task/set-about on the task.
func SetAboutIn(ctx context.Context, tx sqlite.Tx, id ID, about string) (old string, err error) {
	if err := check.Check(ctx, "task", "set-about", check.Facts{Task: string(id)}); err != nil {
		return "", err
	}
	tasks, err := readTasks(tx, byIDParams(id))
	if err != nil {
		return "", err
	}
	t, ok := tasks[id]
	if !ok {
		return "", errs.New(errs.NotFound, "no task with id %s", id)
	}
	if err := db.New(tx).SetAbout(background, aboutParams(id, about)); err != nil {
		return "", err
	}
	return t.About, nil
}

// RestoreAboutIn sets the task id's outcome line back to old in tx, but
// only while it is still from, the line that replaced old: a line set
// since is someone's newer one, and stays. It reports whether it set it.
// It checks task/set-about on the task.
func RestoreAboutIn(ctx context.Context, tx sqlite.Tx, id ID, from, old string) (bool, error) {
	if err := check.Check(ctx, "task", "set-about", check.Facts{Task: string(id)}); err != nil {
		return false, err
	}
	tasks, err := readTasks(tx, byIDParams(id))
	if err != nil {
		return false, err
	}
	t, ok := tasks[id]
	if !ok || t.About != from {
		return false, nil
	}
	if err := db.New(tx).SetAbout(background, aboutParams(id, old)); err != nil {
		return false, err
	}
	return true, nil
}

// SetArchivedIn archives every worktree of the task id in tx, or brings
// them back; a task is archived when every worktree is. It checks
// task/archive on the task.
func SetArchivedIn(ctx context.Context, tx sqlite.Tx, id ID, archived bool) error {
	if err := check.Check(ctx, "task", "archive", check.Facts{Task: string(id)}); err != nil {
		return err
	}
	ids, err := members.WorktreesOf(tx, id)
	if err != nil {
		return err
	}
	return worktree.SetArchived(tx, ids, archived)
}

// SetAddedArchivedIn archives, in tx, worktrees an add has just added to
// the task id, or brings them back. An agent's add to its own stopped task
// keeps the new worktrees archived when the task is, though the agent may
// not archive a task (task/archive): so this checks task/add-repo on the
// task, as the add did, and changes only the worktrees given, each of
// which must be the task's and added by the caller's task (none for the
// user). Any other is a conflict, and nothing changes.
func SetAddedArchivedIn(ctx context.Context, tx sqlite.Tx, id ID, added []worktree.ID, archived bool) error {
	if err := check.Check(ctx, "task", "add-repo", check.Facts{Task: string(id)}); err != nil {
		return err
	}
	a, _ := actor.From(ctx)
	rows, err := worktree.ForIDs(tx, added)
	if err != nil {
		return err
	}
	for _, wid := range added {
		w, ok := rows[wid]
		if !ok {
			return errs.New(errs.Conflict, "worktree %s isn't recorded", wid)
		}
		in, err := members.TaskOf(tx, wid)
		if err != nil {
			return err
		}
		if in != id {
			return errs.New(errs.Conflict, "worktree %s isn't in task %s", w.Qualified(), id.DisplayID())
		}
		if w.AddedBy.TaskID != a.TaskID {
			return errs.New(errs.Conflict, "worktree %s wasn't added by this add's task", w.Qualified())
		}
	}
	return worktree.SetArchived(tx, added, archived)
}

// OtherDiskError is MoveFolder's refusal to move a folder to another
// disk, as wisp moves a folder only by renaming it. It is a conflict, and
// says only what's wrong: each caller says what to do about it.
type OtherDiskError struct {
	From string // the folder
	Dir  string // where it was to go
}

func (e *OtherDiskError) Error() string {
	return fmt.Sprintf("%s and %s are on different disks, and wisp moves a folder only by renaming it", e.From, e.Dir)
}

// ErrCode makes it a conflict (errs.Coded).
func (e *OtherDiskError) ErrCode() errs.Code { return errs.Conflict }

// MoveFolder renames the task taskID's folder from to to, as wisp migrate
// and wisp rename move it, making the folders above to. moved is false
// when from isn't there: a move cut short made it already, or it's gone.
// Nothing is moved over what's at to, a conflict, and nothing is copied:
// a move to another disk is an *OtherDiskError. It checks task/<why> on
// the task.
func MoveFolder(ctx context.Context, why check.Why, taskID ID, from, to string) (moved bool, err error) {
	if err := check.CheckWhy(ctx, why, string(taskID)); err != nil {
		return false, err
	}
	if _, err := os.Lstat(from); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	switch _, err := os.Lstat(to); {
	case err == nil:
		return false, errs.New(errs.Conflict, "%s already exists; wisp won't move %s over it", to, from)
	case !errors.Is(err, fs.ErrNotExist):
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return false, err
	}
	if err := os.Rename(from, to); err != nil {
		if errors.Is(err, syscall.EXDEV) {
			return false, &OtherDiskError{From: from, Dir: filepath.Dir(to)}
		}
		return false, err
	}
	return true, nil
}

// MoveRecords records, in tx, the task taskID's move to m.To: each of its
// worktrees' paths (worktree.SetPlace), and its name and folder. The
// session's name, the snapshot's folders and the agents' resume folders
// are their own domains' (session.RenameIn, snapshot.MoveDirsIn,
// agent.MoveResumeDirsIn), which the caller moves in the same
// transaction. It checks task/<why> on the task.
func MoveRecords(ctx context.Context, tx sqlite.Tx, why check.Why, taskID ID, m Move) error {
	if err := check.CheckWhy(ctx, why, string(taskID)); err != nil {
		return err
	}
	ids, err := members.WorktreesOf(tx, taskID)
	if err != nil {
		return err
	}
	rows, err := worktree.ForIDs(tx, ids)
	if err != nil {
		return err
	}
	for _, w := range rows {
		if err := worktree.SetPlace(tx, w.ID, w.Name, m.Path(w.Path, false)); err != nil {
			return err
		}
	}
	return db.New(tx).RenameTask(background, db.RenameTaskParams{Name: m.Name, Folder: m.Folder, ID: string(taskID)})
}

// RenameRecords records, in tx, wisp rename's new names for the task id:
// each of its worktrees takes newName and the path moves gives it (one
// moves leaves out keeps its path), and the task takes newSession and
// newFolder. The session's name, the snapshot's folders
// and the agents' resume folders are their own domains'
// (session.RenameIn, snapshot.MoveDirsIn, agent.MoveResumeDirsIn), which
// the caller renames in the same transaction. It checks task/rename on
// the task.
func RenameRecords(ctx context.Context, tx sqlite.Tx, id ID, newName, newSession, newFolder string, moves map[worktree.ID]string) error {
	if err := check.CheckWhy(ctx, check.Rename, string(id)); err != nil {
		return err
	}
	ids, err := members.WorktreesOf(tx, id)
	if err != nil {
		return err
	}
	rows, err := worktree.ForIDs(tx, ids)
	if err != nil {
		return err
	}
	for _, w := range rows {
		path, ok := moves[w.ID]
		if !ok {
			path = w.Path
		}
		if err := worktree.SetPlace(tx, w.ID, newName, path); err != nil {
			return err
		}
	}
	return Rename(tx, id, newSession, newFolder)
}
