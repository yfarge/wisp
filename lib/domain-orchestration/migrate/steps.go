package migrate

import (
	"context"
	"fmt"
	"os"
	"strings"

	"wisp/lib/common/stdio"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/tmux"
)

// steps are what the migrate's activities do outside the task's folders
// and records: the session's snapshot, rebuilding the session, Claude's
// folders and the task's settings. Each checks task/migrate first, as the
// caller ctx carries, which refuses every agent and refuses with no
// caller. Tests stand in for them.
type steps struct {
	// CaptureSnapshot saves the task's running session, so ResumeSession
	// can rebuild it as it was.
	CaptureSnapshot func(ctx context.Context, taskID task.ID) error
	// ResumeSession rebuilds the task's stopped session from its
	// snapshot, where its records say it is, as wisp resume does.
	ResumeSession func(ctx context.Context, taskID task.ID) error
	// LinkConversations links Claude's folders for the task's
	// conversations in from to their new place: folder, and to when that
	// isn't folder (a lone worktree's agents ran in it).
	LinkConversations func(ctx context.Context, taskID task.ID, from, to, folder string) error
	// Settings writes the task's .claude/settings.json in folder, and
	// links its skills.
	Settings func(ctx context.Context, taskID task.ID, folder string) error
}

// rebuilder is resume's Deps for d.
func (d Deps) rebuilder() resume.Deps {
	return resume.Deps{Store: d.Store, Exe: d.Exe, Logf: d.Logf,
		Config: resume.Config{Repo: d.Config.Repo, Session: d.Config.Session, Agent: d.Config.Agent}}
}

// steps are the migrate's steps, done for real. Each finds the task's
// session by its id: a resumed run's environment holds the starter's
// TMUX_PANE, which no step may rely on.
func (d Deps) steps() steps {
	st := d.Store
	rb := d.rebuilder()
	return steps{
		// CaptureSnapshot saves the running sessions, as wisp archive does,
		// so the task's can be rebuilt as it was at its new place.
		CaptureSnapshot: func(ctx context.Context, taskID task.ID) error {
			if err := check.CheckWhy(ctx, check.Migrate, string(taskID)); err != nil {
				return err
			}
			d.Capturer.CaptureNow(st)
			return nil
		},
		// ResumeSession rebuilds the task's stopped session where its
		// records say it is, from its snapshot, and starts its agents, as
		// wisp resume does, even when the rebuild failed partway. A session
		// running by now is left as it is; one whose worktree is gone isn't
		// started, and the run says so on its stdout.
		ResumeSession: func(ctx context.Context, taskID task.ID) error {
			if err := check.CheckWhy(ctx, check.Migrate, string(taskID)); err != nil {
				return err
			}
			members, err := task.Members(st, taskID)
			if err != nil || len(members) == 0 || runningSession(members[0]) != "" {
				return err
			}
			if gone := goneWorktrees(members); gone != "" {
				fmt.Fprintf(stdio.Stdout(ctx), "wisp: %s's session isn't started again: the worktree of %s is gone\n", members[0].SessionName(), gone)
				return nil
			}
			snap, _ := snapshot.Get(st, taskID.Qid())
			starts, err := resume.Rebuild(ctx, rb, members, snap, rb.Records([]string{string(taskID)}))
			agent.Starts(ctx, starts, d.Exe, tmux.SendLine)
			return err
		},
		// LinkConversations links Claude's folders for the task's
		// conversations in from to folder, and to to when it isn't folder:
		// the agents of a lone worktree ran in it. Best effort: with no
		// conversation read, no folder is linked.
		LinkConversations: func(ctx context.Context, taskID task.ID, from, to, folder string) error {
			if err := check.CheckWhy(ctx, check.Migrate, string(taskID)); err != nil {
				return err
			}
			transcripts, _ := conversation.TranscriptsOf(st.DB, taskID.Qid())
			out := stdio.Stderr(ctx)
			claude.WarnLinks(out, claude.LinkConversations(transcripts, from, folder))
			if to != folder {
				claude.WarnLinks(out, claude.LinkConversations(transcripts, from, to))
			}
			return nil
		},
		// Settings writes the task's .claude/settings.json in folder and
		// links its repos' skills there.
		Settings: func(ctx context.Context, taskID task.ID, folder string) error {
			if err := check.CheckWhy(ctx, check.Migrate, string(taskID)); err != nil {
				return err
			}
			out := stdio.Stderr(ctx)
			claude.WriteTaskSettings(d.Config.Task.Task.Settings, folder, d.Exe, out)
			if members, err := task.Members(st, taskID); err == nil {
				resume.LinkSkills(out, folder, members, true)
			} else {
				fmt.Fprintf(out, "wisp: warning: not linking the task's skills: %v\n", err)
			}
			return nil
		},
	}
}

// goneWorktrees names the task's worktrees whose folders are gone, ""
// for none.
func goneWorktrees(members []*task.Worktree) string {
	var gone []string
	for _, m := range members {
		if _, err := os.Stat(m.Path); err != nil {
			gone = append(gone, m.Qualified())
		}
	}
	return strings.Join(gone, ", ")
}

// switchClients switches each of clients to the session name, as an
// older wisp migrate's run of its own task asked (Input.Clients). One it
// can't switch, such as one closed since, is a warning on out.
func switchClients(ctx context.Context, key task.ID, clients []string, name string) error {
	if err := check.CheckWhy(ctx, check.Migrate, string(key)); err != nil {
		return err
	}
	out := stdio.Stderr(ctx)
	for _, c := range clients {
		if err := tmux.SwitchClient(c, tmux.SessionTarget(name)); err != nil {
			fmt.Fprintf(out, "wisp: couldn't switch %s to %s: %v\n", c, name, err)
		}
	}
	return nil
}
