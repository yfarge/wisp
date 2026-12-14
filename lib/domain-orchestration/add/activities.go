package add

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/skills"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/trash"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// Each activity's Do and Undo checks the policy first, as the run's
// caller: through the service it calls, or with mayAdd when it writes a
// file or an event itself. An undo reads what it needs from its args and
// from local activities' outputs, which are always stored. A checked
// activity's output is missing when its probe found it done after wisp
// stopped, or when its Do failed: only checkout's undo needs its own, and
// without it, it parks rather than guess (checkout).

// stepArgs are every step's arguments: the add's input, and the repo a
// per-repo step (checkout:, setup:, setup_window:) is for.
type stepArgs struct {
	In   Input  `json:"in"`
	Repo string `json:"repo,omitempty"` // its RepoName
}

func argsOf(c activity.Call) (stepArgs, error) {
	var a stepArgs
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return a, errs.New(errs.Internal, "reading an add step's arguments: %w", err)
	}
	return a, nil
}

// repo is the Repo a per-repo step is for.
func (a stepArgs) repo() (Repo, error) {
	for _, r := range a.In.Repos {
		if r.RepoName == a.Repo {
			return r, nil
		}
	}
	return Repo{}, errs.New(errs.Internal, "the add of %s has no repo %q", a.In.Name, a.Repo)
}

// outputOf reads the output of the done step named step; ok is false when
// it has none.
func outputOf[T any](c activity.Call, step string) (v T, ok bool, err error) {
	raw := c.Outputs[step]
	if len(raw) == 0 || string(raw) == "null" {
		return v, false, nil
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, false, errs.New(errs.Internal, "reading %s's output: %w", step, err)
	}
	return v, true, nil
}

// mayAdd checks the add's own key as ctx's caller: task/create for a new
// task, which every caller may, else task/add-repo on the task.
func mayAdd(ctx context.Context, in Input) error {
	if in.New {
		return check.Check(ctx, "task", "create", check.Facts{})
	}
	return check.Check(ctx, "task", "add-repo", check.Facts{Task: string(in.TaskID)})
}

// unknown is a probe's Unknown, with what it found: a run that parks on
// it says so.
func unknown(format string, a ...any) (probe.Outcome, error) {
	return probe.Unknown, fmt.Errorf(format, a...)
}

// recordsOutput is what records wrote: whether it made the task, and who
// each new worktree's record says added it (the task of the agent, "" for
// the user), by repo name, for the undos that check worktree/remove after
// the record has gone, or while it is there.
type recordsOutput struct {
	Made    bool              `json:"made"`
	AddedBy map[string]string `json:"added_by"`
}

// records writes the task (when new), its worktrees, their members and the
// new task's session row, in the run's transaction. Its undo deletes them,
// and records worktree_removed for each and task_removed for a task it
// made, in the same transaction: the log says removed exactly when the
// rows go, even when the events activity never ran.
func records() activity.Def {
	return activity.Def{
		Kind: activity.Local,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			in := a.In
			r := task.NewRecords{TaskID: in.TaskID, Name: in.Name, Folder: in.Folder, Parent: in.Parent,
				CreatedAt: in.CreatedAt, Checked: in.Checked}
			for _, rp := range in.Repos {
				r.Worktrees = append(r.Worktrees, worktree.Worktree{ID: rp.WorktreeID, Repo: rp.Repo, RepoName: rp.RepoName,
					Name: in.Name, Path: rp.Path, CreatedAt: in.CreatedAt})
			}
			made, err := task.CreateRecords(ctx, c.Tx, r)
			if err != nil {
				return nil, err
			}
			if made {
				if err := session.CreateRecord(ctx, c.Tx, in.TaskID.Qid(), in.Name); err != nil {
					return nil, err
				}
			}
			rows, err := worktree.ForIDs(c.Tx, worktreeIDs(in))
			if err != nil {
				return nil, err
			}
			out := recordsOutput{Made: made, AddedBy: map[string]string{}}
			for _, rp := range in.Repos {
				out.AddedBy[rp.RepoName] = rows[rp.WorktreeID].AddedBy.TaskID
			}
			return out, nil
		},
		Undo: func(ctx context.Context, c activity.Call) error {
			a, err := argsOf(c)
			if err != nil {
				return err
			}
			in := a.In
			out, ok, err := outputOf[recordsOutput](c, "records")
			if err != nil {
				return err
			}
			if !ok {
				out.Made = in.New
			}
			if err := task.DeleteRecords(ctx, c.Tx, in.TaskID, worktreeIDs(in), out.Made); err != nil {
				return err
			}
			if out.Made {
				if err := session.DeleteRecord(ctx, c.Tx, in.TaskID.Qid()); err != nil {
					return err
				}
			}
			for _, rp := range in.Repos {
				if err := log.RecordIn(ctx, c.Tx, log.Event{Kind: log.WorktreeRemoved, Task: in.Name, TaskID: in.TaskID.Qid(),
					Repo: rp.RepoName}); err != nil {
					return err
				}
			}
			if out.Made {
				return log.RecordIn(ctx, c.Tx, log.Event{Kind: log.TaskRemoved, Task: in.Name, TaskID: in.TaskID.Qid()})
			}
			return nil
		},
	}
}

func worktreeIDs(in Input) []worktree.ID {
	var ids []worktree.ID
	for _, r := range in.Repos {
		ids = append(ids, r.WorktreeID)
	}
	return ids
}

// folderOutput says whether folder made the task's folder.
type folderOutput struct {
	Made bool `json:"made"`
}

// folder makes the task's folder. Its undo removes a new task's folder
// when it is empty: wisp add refuses a new task whose folder is there, so
// a new task's folder is the add's, and an empty folder holds nothing to
// lose. A task joined keeps its folder.
func folder() activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			if err := mayAdd(ctx, a.In); err != nil {
				return nil, err
			}
			made, err := task.MakeFolder(ctx, a.In.Folder)
			if err != nil {
				return nil, err
			}
			return folderOutput{Made: made}, nil
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			a, err := argsOf(c)
			if err != nil {
				return probe.Unknown, err
			}
			switch fi, err := os.Stat(a.In.Folder); {
			case err == nil && fi.IsDir():
				return probe.Happened, nil
			case err == nil:
				return unknown("%s is there, but isn't a folder", a.In.Folder)
			case errors.Is(err, fs.ErrNotExist):
				return probe.NotHappened, nil
			default:
				return probe.Unknown, err
			}
		},
		Undo: func(ctx context.Context, c activity.Call) error {
			a, err := argsOf(c)
			if err != nil || !a.In.New {
				return err
			}
			return task.RemoveFolderIfEmpty(ctx, a.In.TaskID, a.In.Folder)
		},
	}
}

// checkout makes a repo's worktree on the task's branch (worktree.Checkout),
// and gives what it made. Its probe is worktree.CheckedOut. Its undo
// moves the worktree into the trash, so an ignored file you put in it
// isn't deleted, and git forgets it; it deletes the branch when the
// checkout made it; but it parks on a worktree with changes or commits
// (worktree.Uncheckout). With no output (a probe found it done after
// wisp stopped, or its Do failed after making it), or one that says the
// checkout found the worktree there (Made.Found), the undo can't tell the
// worktree it made from one someone else made on the branch: a worktree
// there parks the run, so you remove it yourself if it's the add's; a
// worktree gone is forgotten, and its branch kept.
func checkout() activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			rp, err := a.repo()
			if err != nil {
				return nil, err
			}
			m, err := worktree.Checkout(ctx, a.In.TaskID.Qid(), rp.Dir, rp.Path, a.In.Name, a.In.BaseRef, c.Out)
			var coded errs.Coded
			switch {
			case err != nil && !errors.As(err, &coded):
				// git's error, as wisp add has always given it: naming the
				// repo. Uncoded, so it is tried again.
				return nil, fmt.Errorf("creating the %s worktree: %w", rp.RepoName, err)
			case err != nil:
				return nil, err
			}
			return m, nil
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			a, err := argsOf(c)
			if err != nil {
				return probe.Unknown, err
			}
			rp, err := a.repo()
			if err != nil {
				return probe.Unknown, err
			}
			if outcome := worktree.CheckedOut(rp.Path, a.In.Name); outcome != probe.Unknown {
				return outcome, nil
			}
			return unknown("%s holds something that isn't a worktree on %s", rp.Path, a.In.Name)
		},
		Undo: func(ctx context.Context, c activity.Call) error {
			a, err := argsOf(c)
			if err != nil {
				return err
			}
			rp, err := a.repo()
			if err != nil {
				return err
			}
			recs, _, err := outputOf[recordsOutput](c, "records")
			if err != nil {
				return err
			}
			m, ok, err := outputOf[worktree.Made](c, "checkout:"+rp.RepoName)
			if err != nil {
				return err
			}
			switch {
			case !ok && worktree.Exists(rp.Path):
				return errs.New(errs.Conflict, "wisp can't tell whether %s is the worktree it made (it found the checkout done "+
					"without what it made); remove it yourself if it is", rp.Path)
			case m.Found && worktree.Exists(rp.Path):
				return errs.New(errs.Conflict, "wisp can't tell whether %s is the worktree it made (the checkout found it "+
					"there); remove it yourself if it is", rp.Path)
			}
			return worktree.Uncheckout(ctx, a.In.TaskID.Qid(), rp.WorktreeID, recs.AddedBy[rp.RepoName], rp.Dir, rp.Path, a.In.Name, m,
				discardInto(ctx, a.In.TrashDir, worktree.Worktree{RepoName: rp.RepoName, Name: a.In.Name}))
		},
	}
}

// discardInto is how checkout's undo discards a worktree it made: it
// moves it into trashDir (trash.Trash), named as wisp remove names w's
// entries, for the purge to delete. nil, for a run from before the trash
// (no trashDir), has Uncheckout remove it with git.
func discardInto(ctx context.Context, trashDir string, w worktree.Worktree) func(path string) error {
	if trashDir == "" {
		return nil
	}
	return func(path string) error {
		_, err := trash.Trash(ctx, path, trashDir, trash.Label(w), time.Now())
		return err
	}
}

// events records task_created for a new task and worktree_added for each
// repo, once the worktrees are there, in the run's transaction. records'
// undo records their removal, with the rows.
func events() activity.Def {
	return activity.Def{
		Kind: activity.Local,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			in := a.In
			if err := mayAdd(ctx, in); err != nil {
				return nil, err
			}
			if in.New {
				if err := log.RecordIn(ctx, c.Tx, log.Event{Kind: log.TaskCreated, Task: in.Name, TaskID: in.TaskID.Qid()}); err != nil {
					return nil, err
				}
			}
			for _, rp := range in.Repos {
				if err := log.RecordIn(ctx, c.Tx, log.Event{Kind: log.WorktreeAdded, Task: in.Name, TaskID: in.TaskID.Qid(),
					Repo: rp.RepoName}); err != nil {
					return nil, err
				}
			}
			return nil, nil
		},
	}
}

// brief writes BRIEF.md in a new task's folder. Its undo removes it when
// it still holds the brief, and parks when you have changed it.
func brief() activity.Def {
	path := func(in Input) string { return filepath.Join(in.Folder, "BRIEF.md") }
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			if err := mayAdd(ctx, a.In); err != nil {
				return nil, err
			}
			return nil, os.WriteFile(path(a.In), []byte(a.In.Brief), 0o644)
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			a, err := argsOf(c)
			if err != nil {
				return probe.Unknown, err
			}
			switch b, err := os.ReadFile(path(a.In)); {
			case errors.Is(err, fs.ErrNotExist):
				return probe.NotHappened, nil
			case err == nil && string(b) == a.In.Brief:
				return probe.Happened, nil
			case err == nil:
				return unknown("%s holds something other than the brief", path(a.In))
			default:
				return probe.Unknown, err
			}
		},
		Undo: func(ctx context.Context, c activity.Call) error {
			a, err := argsOf(c)
			if err != nil {
				return err
			}
			if err := mayAdd(ctx, a.In); err != nil {
				return err
			}
			b, err := os.ReadFile(path(a.In))
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return nil
			case err != nil:
				return err
			case string(b) != a.In.Brief:
				return errs.New(errs.Conflict, "%s has changed since wisp wrote it", path(a.In))
			}
			return os.Remove(path(a.In))
		},
	}
}

// aboutOutput is the outcome line the task had before.
type aboutOutput struct {
	Old string `json:"old"`
}

// about sets the task's outcome line and records about_set, as wisp about
// does. Its undo sets the old line back while the line is still the one
// the add set (task.RestoreAboutIn), and records that for a task it
// didn't make; a line set since is newer, and stays.
func about() activity.Def {
	return activity.Def{
		Kind: activity.Local,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			in := a.In
			old, err := task.SetAboutIn(ctx, c.Tx, in.TaskID, in.About)
			if err != nil {
				return nil, err
			}
			if err := log.RecordIn(ctx, c.Tx, aboutSet(in, in.About)); err != nil {
				return nil, err
			}
			return aboutOutput{Old: old}, nil
		},
		Undo: func(ctx context.Context, c activity.Call) error {
			a, err := argsOf(c)
			if err != nil {
				return err
			}
			in := a.In
			out, _, err := outputOf[aboutOutput](c, "about")
			if err != nil {
				return err
			}
			restored, err := task.RestoreAboutIn(ctx, c.Tx, in.TaskID, in.About, out.Old)
			if err != nil {
				return err
			}
			if in.New || !restored {
				return nil
			}
			return log.RecordIn(ctx, c.Tx, aboutSet(in, out.Old))
		},
	}
}

func aboutSet(in Input, text string) log.Event {
	return log.Event{Kind: log.AboutSet, Task: in.Name, TaskID: in.TaskID.Qid(), Detail: map[string]any{"about": text}}
}

// settingsOutput is the hash of the settings file settings wrote: ""
// when it wrote none.
type settingsOutput struct {
	SHA256 string `json:"sha256"`
}

// fileHash is the hex sha256 of the file at path.
func fileHash(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// settings writes the task's Claude settings and links its repos' skills
// (steps.Settings), and gives the hash of the file it wrote. A file it
// can't write is a warning, and the add goes on without it. Any error
// reading the file back counts as having written none: the output has no
// hash. Its undo removes a new task's settings file when it still holds
// what it wrote, keeps it when the output has no hash, and parks when you
// have changed it, or when there is no output to tell (a probe found it
// written, or its Do failed). It then removes the skill links wisp made
// (skills.Unlink), and .claude when that leaves it empty, so the folder's
// undo can remove the folder; anything else there stays. A task joined
// had its settings before, as the add rewrote them; wisp add links its
// skills again once a run completes.
func settings(s steps) activity.Def {
	file := func(in Input) string { return filepath.Join(in.Folder, ".claude", "settings.json") }
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			if err := mayAdd(ctx, a.In); err != nil {
				return nil, err
			}
			if err := s.Settings(ctx, a.In.TaskID, a.In.Folder, c.Out); err != nil {
				return nil, err
			}
			sum, err := fileHash(file(a.In))
			if err != nil {
				// Any error reading it back, as when Settings couldn't
				// write it and said so, counts as wrote none: the output
				// has no hash, and the undo keeps whatever file is there.
				return settingsOutput{}, nil
			}
			return settingsOutput{SHA256: sum}, nil
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			a, err := argsOf(c)
			if err != nil {
				return probe.Unknown, err
			}
			switch _, err := os.Stat(file(a.In)); {
			case err == nil:
				return probe.Happened, nil
			case errors.Is(err, fs.ErrNotExist):
				return probe.NotHappened, nil
			default:
				return probe.Unknown, err
			}
		},
		Undo: func(ctx context.Context, c activity.Call) error {
			a, err := argsOf(c)
			if err != nil || !a.In.New {
				return err
			}
			if err := mayAdd(ctx, a.In); err != nil {
				return err
			}
			out, ok, err := outputOf[settingsOutput](c, "settings")
			if err != nil {
				return err
			}
			switch sum, err := fileHash(file(a.In)); {
			case errors.Is(err, fs.ErrNotExist):
			case err != nil:
				return err
			case !ok:
				return errs.New(errs.Conflict, "wisp can't tell whether %s is the file it wrote (it found the settings "+
					"written without what it wrote); remove it yourself if it is", file(a.In))
			case out.SHA256 == "":
				// It wrote none: the file there isn't its own.
			case sum != out.SHA256:
				return errs.New(errs.Conflict, "%s has changed since wisp wrote it", file(a.In))
			default:
				if err := os.Remove(file(a.In)); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
			var repos []skills.Repo
			for _, rp := range a.In.Repos {
				repos = append(repos, skills.Repo{Name: rp.RepoName, Path: rp.Path})
			}
			if res := skills.Unlink(a.In.Folder, repos); len(res.Errors) > 0 {
				return errors.New(strings.Join(res.Errors, "; "))
			}
			dir := filepath.Dir(file(a.In))
			if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
				return os.Remove(dir)
			}
			return nil
		},
	}
}

// resume brings your stopped task back (resumeIt). Its output says it
// did, and whether the task was archived: a session running by then, as
// when you resumed the task yourself, is left as it is, with no output.
// Its probe is whether the task's session runs (sessionRuns). Its undo
// stops the session it started, by its tag, and archives the task again
// if it was (unresume); with no output (it started nothing, or a probe
// found the session running, or its Do failed) the session is left
// running, as wisp can't tell it started it.
func resume(s steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			if err := mayAdd(ctx, a.In); err != nil {
				return nil, err
			}
			out, err := resumeIt(ctx, s, a.In)
			if err != nil || !out.Resumed {
				return nil, err
			}
			return out, nil
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			a, err := argsOf(c)
			if err != nil {
				return probe.Unknown, err
			}
			return sessionRuns(a.In)
		},
		Undo: func(ctx context.Context, c activity.Call) error {
			a, err := argsOf(c)
			if err != nil {
				return err
			}
			out, ok, err := outputOf[windowsOutput](c, "resume")
			if err != nil || !ok || !out.Resumed {
				return err
			}
			return unresume(ctx, s, a.In, out)
		},
	}
}

// resumeIt brings your stopped task back (steps.ResumeSession), noting
// first whether the task was archived. Resumed says this call started the
// session; when it then fails, it puts the task back as it found it
// (unresume), so a try again starts from there.
func resumeIt(ctx context.Context, s steps, in Input) (windowsOutput, error) {
	var out windowsOutput
	if err := s.InTx(ctx, in.TaskID, func(tx sqlite.Tx) error {
		was, err := wasArchived(tx, in)
		out.WasArchived = was
		return err
	}); err != nil {
		return windowsOutput{}, err
	}
	resumed, err := s.ResumeSession(ctx, in)
	out.Resumed = resumed
	if err != nil && resumed {
		err = errors.Join(err, unresume(ctx, s, in, out))
	}
	if err != nil || !resumed {
		return windowsOutput{}, err
	}
	return out, nil
}

// sessionRuns is a probe of whether the task's session runs: the one
// tagged with its id (session.IsRunning). One that only has the task's
// name may be wisp's or anyone's: Unknown, saying so.
func sessionRuns(in Input) (probe.Outcome, error) {
	if _, err := session.Running(); err != nil {
		return probe.Unknown, err
	}
	outcome := session.IsRunning(in.TaskID.Qid(), in.Name)
	if outcome == probe.Unknown {
		return untagged(in)
	}
	return outcome, nil
}

// untagged is Unknown, for a session of the task's name that isn't tagged
// with its id.
func untagged(in Input) (probe.Outcome, error) {
	return unknown("a session named %s runs, but it isn't tagged with %s's id", in.Name, in.Name)
}

// keptOutput says whether keep_stopped archived the new worktrees.
type keptOutput struct {
	Archived bool `json:"archived"`
}

// keepStopped is an agent's add to a stopped task: the task stays as it
// is, and the new worktrees are archived when it is (every worktree it
// had before is), in the run's transaction (keepStoppedIn). Its undo
// brings them back.
func keepStopped() activity.Def {
	return activity.Def{
		Kind: activity.Local,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			if err := mayAdd(ctx, a.In); err != nil {
				return nil, err
			}
			archived, err := keepStoppedIn(ctx, c.Tx, a.In)
			if err != nil {
				return nil, err
			}
			return keptOutput{Archived: archived}, nil
		},
		Undo: func(ctx context.Context, c activity.Call) error {
			a, err := argsOf(c)
			if err != nil {
				return err
			}
			out, _, err := outputOf[keptOutput](c, "keep_stopped")
			if err != nil || !out.Archived {
				return err
			}
			return task.SetAddedArchivedIn(ctx, c.Tx, a.In.TaskID, worktreeIDs(a.In), false)
		},
	}
}

// keepStoppedIn is what an agent's add to a stopped task does, in tx,
// whether it found the task stopped when planned (keep_stopped) or while
// it ran (windows): it archives the new worktrees when every worktree the
// task had before is archived, and says whether it did. An agent may not
// archive a task, so this archives only what the add added
// (task.SetAddedArchivedIn, under task/add-repo).
func keepStoppedIn(ctx context.Context, tx sqlite.Tx, in Input) (bool, error) {
	archived, err := wasArchived(tx, in)
	if err != nil || !archived {
		return false, err
	}
	if err := task.SetAddedArchivedIn(ctx, tx, in.TaskID, worktreeIDs(in), true); err != nil {
		return false, err
	}
	return true, nil
}

// wasArchived reports whether every worktree the task had before the add
// is archived: the task is.
func wasArchived(tx sqlite.Tx, in Input) (bool, error) {
	rows, err := worktree.ForIDs(tx, in.Existing)
	if err != nil {
		return false, err
	}
	var had []worktree.Worktree
	for _, w := range rows {
		had = append(had, w)
	}
	return task.Archived(had), nil
}

// setupOutput is the setup run setup recorded, and whether it gave the
// task its port block.
type setupOutput struct {
	Run       runs.ID `json:"run"`
	TookBlock bool    `json:"took_block"`
}

// setupTarget is the repo's worktree as its setup runs see it.
func setupTarget(in Input, rp Repo) runs.Target {
	return runs.Target{ID: rp.WorktreeID, TaskID: in.TaskID.Qid(), Label: rp.RepoName + "/" + in.Name, Path: rp.Path, Logs: in.Logs}
}

// setup records a repo's setup run before its window starts it
// (runs.BeginIn), so the windows that wait for setup wait. Its undo
// deletes the run and its log, and gives the port block back when the run
// took it (runs.DeleteRun). Before that, when the run had started (its
// window recorded its pane: steps.SetupStarted), it tears the repo down
// as wisp remove would (Decision 34), outside the undo's transaction
// (UndoFirst), as a script may take its time. A teardown that fails
// parks the run there, saying the first line of why (teardownFailed): the
// setup run and the worktree stay, for you to clear.
func setup(s steps) activity.Def {
	return activity.Def{
		Kind: activity.Local,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			rp, err := a.repo()
			if err != nil {
				return nil, err
			}
			t := setupTarget(a.In, rp)
			id, took, err := runs.BeginIn(ctx, c.Tx, &t)
			if err != nil {
				return nil, err
			}
			return setupOutput{Run: id, TookBlock: took}, nil
		},
		Undo: func(ctx context.Context, c activity.Call) error {
			a, err := argsOf(c)
			if err != nil {
				return err
			}
			rp, err := a.repo()
			if err != nil {
				return err
			}
			out, ok, err := outputOf[setupOutput](c, "setup:"+rp.RepoName)
			if err != nil || !ok {
				return err
			}
			t := setupTarget(a.In, rp)
			return runs.DeleteRun(ctx, c.Tx, &t, out.Run, out.TookBlock)
		},
		UndoFirst: func(ctx context.Context, c activity.Call) error {
			a, err := argsOf(c)
			if err != nil {
				return err
			}
			rp, err := a.repo()
			if err != nil {
				return err
			}
			out, ok, err := outputOf[setupOutput](c, "setup:"+rp.RepoName)
			if err != nil || !ok {
				return err
			}
			started, err := s.SetupStarted(ctx, out.Run)
			if err != nil || !started {
				return err
			}
			if err := s.Teardown(ctx, a.In, rp); err != nil {
				return teardownFailed(ctx, err)
			}
			return nil
		},
	}
}

// setupRuns are the setup runs the setup steps recorded, by repo name.
func setupRuns(c activity.Call, in Input) (map[string]runs.ID, error) {
	out := map[string]runs.ID{}
	for _, rp := range in.Repos {
		if !rp.HasSetup {
			continue
		}
		s, _, err := outputOf[setupOutput](c, "setup:"+rp.RepoName)
		if err != nil {
			return nil, err
		}
		out[rp.RepoName] = s.Run
	}
	return out, nil
}

// windowsOutput is what windows did besides opening windows, for a task
// joined whose session stopped while the add ran: your add resumed it
// (Resumed; WasArchived says the task was archived), or an agent's kept it
// stopped (Kept; Archived says the new worktrees were archived with it).
type windowsOutput struct {
	Resumed     bool `json:"resumed,omitempty"`
	WasArchived bool `json:"was_archived,omitempty"`
	Kept        bool `json:"kept,omitempty"`
	Archived    bool `json:"archived,omitempty"`
}

// windows opens a new task's session (steps.OpenSession), or each new
// repo's windows in the task's session (steps.OpenRepoWindows). Its probe
// asks tmux (windowsOpen). The task's session is the one tagged with its
// id (session.Tagged), which OpenSession tags.
//
// A task joined may have stopped since the add was planned, as when you
// archive it. Then an agent's add keeps it stopped, as keep_stopped does
// (keepStoppedIn), and opens no windows; your add brings it back, as
// resume does (resumeIt), and opens the windows in it. Its output says
// which; it says resumed only when its own call started the session, so
// a session you resumed meanwhile is never stopped by its undo.
//
// Its undo stops the session for a new task; for a task joined it closes
// each new repo's windows in it (session.CloseRepoWindows), or stops the
// session it resumed and archives the task again if it was, or brings
// back the worktrees it archived. A session that only has the task's name
// may not be wisp's: the undo leaves it, and its windows, alone.
func windows(s steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			in := a.In
			if err := mayAdd(ctx, in); err != nil {
				return nil, err
			}
			setups, err := setupRuns(c, in)
			if err != nil {
				return nil, err
			}
			if in.New {
				return nil, s.OpenSession(ctx, in, setups, c.Stdout)
			}
			var out windowsOutput
			if session.IsRunning(in.TaskID.Qid(), in.Name) == probe.NotHappened {
				if in.Agent {
					err := s.InTx(ctx, in.TaskID, func(tx sqlite.Tx) error {
						archived, err := keepStoppedIn(ctx, tx, in)
						out = windowsOutput{Kept: true, Archived: archived}
						return err
					})
					if err != nil {
						return nil, err
					}
					return out, nil
				}
				// Resumed only when this call started the session: one
				// you resumed meanwhile is yours.
				if out, err = resumeIt(ctx, s, in); err != nil {
					return nil, err
				}
			}
			for _, rp := range in.Repos {
				if err := s.OpenRepoWindows(ctx, in, rp.RepoName, setups[rp.RepoName]); err != nil {
					// A try again starts from the task as it found it.
					if out.Resumed {
						err = errors.Join(err, unresume(ctx, s, in, out))
					}
					return nil, err
				}
			}
			if out == (windowsOutput{}) {
				return nil, nil
			}
			return out, nil
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			a, err := argsOf(c)
			if err != nil {
				return probe.Unknown, err
			}
			return windowsOpen(a.In)
		},
		Undo: func(ctx context.Context, c activity.Call) error {
			a, err := argsOf(c)
			if err != nil {
				return err
			}
			in := a.In
			if in.New {
				return session.Stop(ctx, in.TaskID.Qid())
			}
			out, _, err := outputOf[windowsOutput](c, "windows")
			if err != nil {
				return err
			}
			switch {
			case out.Kept && out.Archived:
				return s.InTx(ctx, in.TaskID, func(tx sqlite.Tx) error {
					return task.SetAddedArchivedIn(ctx, tx, in.TaskID, worktreeIDs(in), false)
				})
			case out.Kept:
				return nil
			case out.Resumed:
				return unresume(ctx, s, in, out)
			}
			recs, _, err := outputOf[recordsOutput](c, "records")
			if err != nil {
				return err
			}
			name := session.Tagged(in.TaskID.Qid())
			var failed []error
			for _, rp := range in.Repos {
				err := session.CloseRepoWindows(ctx, in.TaskID.Qid(), rp.WorktreeID.Qid(), recs.AddedBy[rp.RepoName], name, rp.RepoName)
				if errs.CodeOf(err) == errs.RefusedForAgent || errors.Is(err, check.ErrNoCaller) {
					return err
				}
				if err != nil {
					failed = append(failed, err)
				}
			}
			return errors.Join(failed...)
		},
	}
}

// unresume undoes windows' resume of your stopped task: it stops the
// session tagged with the task, and archives the task again if it was.
func unresume(ctx context.Context, s steps, in Input, out windowsOutput) error {
	if err := session.Stop(ctx, in.TaskID.Qid()); err != nil {
		return err
	}
	if !out.WasArchived {
		return nil
	}
	return s.InTx(ctx, in.TaskID, func(tx sqlite.Tx) error { return task.SetArchivedIn(ctx, tx, in.TaskID, true) })
}

// windowsOpen is windows' probe. For a new task it is whether the
// session tagged with its id runs: that session is this run's alone, with
// any of its windows. For a task joined it is whether the task's session,
// the one tagged with its id, runs with each new repo's windows
// (repo:<window>, setup's aside); none hasn't happened yet, and opening
// them again opens nothing twice. Some of them is unknown. With no tagged session, one that only
// has the task's name is unknown too: wisp can't tell whether it is its
// own, or whether the windows in it are.
func windowsOpen(in Input) (probe.Outcome, error) {
	running, err := session.Running()
	if err != nil {
		return probe.Unknown, err
	}
	name := session.Tagged(in.TaskID.Qid())
	if name == "" {
		if _, ok := running[in.Name]; ok {
			return untagged(in)
		}
		return probe.NotHappened, nil
	}
	if in.New {
		// The session tagged with a new task is this run's alone, however
		// many of its windows a try opened before it failed.
		return probe.Happened, nil
	}
	ws := running[name]
	open := 0
	for _, rp := range in.Repos {
		for _, w := range ws {
			if session.IsRepoWindow(w.Name, rp.RepoName) && w.Name != runs.WindowName(rp.RepoName, true) {
				open++
				break
			}
		}
	}
	switch {
	case open == len(in.Repos):
		return probe.Happened, nil
	case open == 0:
		return probe.NotHappened, nil
	}
	return unknown("session %s has windows of %d of the %d new repos", name, open, len(in.Repos))
}

// setupWindow opens a repo's setup window, which runs the setup run its
// setup step recorded (steps.OpenSetupWindow); with no run recorded it
// opens none. Its probe is whether the
// window is there, in the session tagged with the task; windows' undo
// closes it with the rest.
// errStoppedMeanwhile is OpenSetupWindow's for an agent's add to a task
// whose session stopped after the windows step: it opens no window.
var errStoppedMeanwhile = errors.New("the task's session stopped meanwhile")

// setupWindowOutput is setup_window's output when it opened no window as
// the task stopped meanwhile (Kept), so the add says it kept the task
// stopped, as windows' Kept does.
type setupWindowOutput struct {
	Kept bool `json:"kept,omitempty"`
}

func setupWindow(s steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			if err := mayAdd(ctx, a.In); err != nil {
				return nil, err
			}
			rp, err := a.repo()
			if err != nil {
				return nil, err
			}
			if w, _, err := outputOf[windowsOutput](c, "windows"); err != nil || w.Kept {
				return nil, err // kept stopped: your wisp resume runs the setup
			}
			out, _, err := outputOf[setupOutput](c, "setup:"+rp.RepoName)
			if err != nil || out.Run == "" {
				// No run to type: migration 23 removed a gone run's, and a
				// setup step a probe found had happened has no output.
				return nil, err
			}
			err = s.OpenSetupWindow(ctx, a.In, rp.RepoName, out.Run)
			if errors.Is(err, errStoppedMeanwhile) {
				// The run reads as died: the user's resume reruns it.
				return setupWindowOutput{Kept: true}, nil
			}
			return nil, err
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			a, err := argsOf(c)
			if err != nil {
				return probe.Unknown, err
			}
			running, err := session.Running()
			if err != nil {
				return probe.Unknown, err
			}
			name := runs.WindowName(a.Repo, true)
			for _, w := range running[session.Tagged(a.In.TaskID.Qid())] {
				if w.Name == name {
					return probe.Happened, nil
				}
			}
			return probe.NotHappened, nil
		},
	}
}
