package resume

import (
	"context"
	"io"

	"wisp/lib/common/errs"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/tmux"
)

// Workflow is resume, its activities working with d.
func Workflow(d Deps) run.Workflow {
	return workflow(d.Store, d.steps())
}

// members are the task's worktrees, its first holding its folder and
// session's name; a task with none is not found.
func (d Deps) members(id task.ID, name string) ([]*task.Worktree, error) {
	ms, err := task.Members(d.Store, id)
	if err == nil && len(ms) == 0 {
		err = errs.New(errs.NotFound, "%s has no worktrees", name)
	}
	return ms, err
}

// steps are the resume's steps, done for real. Each finds the task's
// session by its id: a run wispd resumes runs with the starter's
// environment, which no step may rely on for the session.
func (d Deps) steps() steps {
	st := d.Store
	return steps{
		// Settings writes the task folder's .claude/settings.json, the
		// [task] settings and the hook router (claude.WriteTaskSettings),
		// and links its worktrees' skills into it (LinkSkills). Anything
		// it can't do is a warning on out.
		Settings: func(ctx context.Context, in Input, out io.Writer) error {
			if err := mayResume(ctx, in); err != nil {
				return err
			}
			ms, err := d.members(in.TaskID, in.Task)
			if err != nil {
				return err
			}
			if folder := ms[0].Folder; folder != "" {
				claude.WriteTaskSettings(d.Config.Task.Task.Settings, folder, d.Exe, out)
				LinkSkills(out, folder, ms, false)
			}
			return nil
		},
		// Rebuild builds the task's session when none of its runs
		// (Rebuild), from its snapshot, else from [[windows]]. A session
		// that runs, or one it built, is tagged with the task's id unless
		// a tag names it already (a tag set before migration 16 holds its
		// display id, and stays), and its panes are registered.
		Rebuild: func(ctx context.Context, in Input) (Rebuilt, error) {
			if err := mayResume(ctx, in); err != nil {
				return Rebuilt{}, err
			}
			ms, err := d.members(in.TaskID, in.Task)
			if err != nil {
				return Rebuilt{}, err
			}
			key := in.TaskID.Qid()
			got := Rebuilt{Session: sessionOf(ms[0])}
			if !tmux.SessionExists(got.Session) {
				snap, _ := snapshot.Get(st, key)
				got.Session, got.Built = ms[0].SessionName(), true
				starts, err := Rebuild(ctx, d, ms, snap, d.Records([]string{string(in.TaskID)}))
				got.Starts = starts
				if err != nil {
					got.Running = tmux.SessionExists(got.Session)
					got.Error, got.Code = err.Error(), string(errs.CodeOf(err))
					return got, nil
				}
			}
			got.Running = true
			if !session.TagNames(session.TagOf(got.Session), key) {
				if err := tmux.SetSessionOption(got.Session, session.Tag, string(in.TaskID)); err != nil {
					got.Error, got.Code = err.Error(), string(errs.CodeOf(err))
					return got, nil
				}
			}
			d.TagPanes(got.Session)
			return got, nil
		},
		// Setup gives each worktree whose last setup failed a fresh setup
		// window in the running session, unless the failed one is still
		// open with its retry key.
		Setup: func(ctx context.Context, in Input) error {
			if err := mayResume(ctx, in); err != nil {
				return err
			}
			ms, err := d.members(in.TaskID, in.Task)
			if err != nil {
				return err
			}
			name := sessionOf(ms[0])
			for _, m := range ms {
				if !runs.NeedsRerun(st, m.ID) || tmux.WindowExists(name, runs.WindowName(m.RepoName, m.InTask)) {
					continue
				}
				id, err := d.beginSetup(m)
				if err != nil {
					return err
				}
				if id != "" {
					if err := d.OpenSetupWindow(m, id); err != nil {
						return err
					}
				}
			}
			return nil
		},
		// Agents starts the agents a few at a time (agent.Starts), each
		// one resumed watched (Watch), each line typed only into the pane
		// the rebuild tagged (sendToItsPane).
		Agents: func(ctx context.Context, starts []agent.ToStart) agent.Started {
			send := sendToItsPane(starts, func(tp string) (string, error) { return tmux.DisplayMessage(tp, "#{"+pane.Tag+"}") }, tmux.SendLine)
			return agent.Starts(ctx, starts, d.Exe, send, d.Watch.For(ctx))
		},
	}
}

// sendToItsPane is send for starts, the agents a rebuild gave: a line
// goes to a pane only while its tag (tagOf) is the start's pane id. The
// %N ids are the rebuild's output, so a tmux server that restarted before
// a resumed run's agents step may have given one to another session's
// pane, which must not get the line: that start fails, and says why.
func sendToItsPane(starts []agent.ToStart, tagOf func(tmuxPane string) (string, error), send func(tmuxPane, line string) error) func(string, string) error {
	ids := map[string]string{}
	for _, s := range starts {
		ids[s.TmuxPane] = s.PaneID
	}
	return func(tmuxPane, line string) error {
		tag, err := tagOf(tmuxPane)
		if err != nil {
			return err
		}
		if want := ids[tmuxPane]; want == "" || tag != want {
			return errs.New(errs.Conflict, "pane %s is no longer the one wisp rebuilt", tmuxPane)
		}
		return send(tmuxPane, line)
	}
}
