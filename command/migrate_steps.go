package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"wisp/config"
	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-orchestration/migrate"
	"wisp/lib/domain-orchestration/resume"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// migrateConfig is what every run of the migrate workflow reads: the
// tasks folder, the old root, which windows run agents, and the database.
func migrateConfig(st *sqlite.Store, cfg *config.Config) migrate.Config {
	return migrate.Config{TasksDir: cfg.TasksDir, OldRoot: cfg.OldRoot, AgentWindow: agentWindow(cfg), Store: st}
}

// migrateSteps fills the migrate workflow's Steps: what stays in wisp's
// command until the daemon (Decision 16), because it shares code with
// wisp resume, wisp rename and wisp add. Each checks task/migrate first,
// as the run's caller ctx carries, which refuses every agent and refuses
// with no caller; ClientsOn, a read, alone takes no caller. Each finds
// the task's session by its id: a resumed run's environment holds the
// starter's TMUX_PANE, which no step may rely on.
func migrateSteps(st *sqlite.Store, cfg *config.Config) migrate.Steps {
	return migrate.Steps{
		// CaptureSnapshot saves the running sessions, as wisp archive does,
		// so the task's can be rebuilt as it was at its new place.
		CaptureSnapshot: func(ctx context.Context, taskID task.ID) error {
			if err := policycheck.CheckWhy(ctx, policycheck.Migrate, string(taskID)); err != nil {
				return err
			}
			captureSnapshots(st, processes())
			return nil
		},
		ClientsOn: session.ClientsOn,
		// SwitchAway moves a terminal to its last session, or the next, so
		// stopping the task's session doesn't detach it. With no other
		// session there is nowhere to go, and it stays: no error, as
		// wisp migrate has always left it.
		SwitchAway: func(ctx context.Context, client string) error {
			if err := policycheck.Check(ctx, "task", "migrate", policycheck.Facts{}); err != nil {
				return err
			}
			_ = tmux.SwitchToLast(client)
			return nil
		},
		// SwitchBack switches terminals to the task's session again; one it
		// can't switch, such as one closed since, is its error, which the
		// workflow prints as a warning.
		SwitchBack: func(ctx context.Context, clients []string, name string) error {
			if err := policycheck.Check(ctx, "task", "migrate", policycheck.Facts{}); err != nil {
				return err
			}
			var errs []error
			for _, c := range clients {
				errs = append(errs, tmux.SwitchClient(c, tmux.SessionTarget(name)))
			}
			return errors.Join(errs...)
		},
		// ResumeSession rebuilds the task's stopped session where its
		// records say it is, from its snapshot, and starts its agents, as
		// wisp resume does. A session running by now (runningSession) is
		// left as it is; one whose worktree is gone isn't started, and wisp
		// says so.
		ResumeSession: func(ctx context.Context, taskID task.ID) error {
			if err := policycheck.CheckWhy(ctx, policycheck.Migrate, string(taskID)); err != nil {
				return err
			}
			members, err := task.Members(st, taskID)
			if err != nil || len(members) == 0 || runningSession(members[0]) != "" {
				return err
			}
			name := members[0].SessionName()
			if gone := goneWorktrees(members); gone != "" {
				fmt.Printf("wisp: %s's session isn't started again: the worktree of %s is gone\n", name, gone)
				return nil
			}
			snap, _ := snapshot.Get(st, taskID.Qid())
			starts, err := buildSession(st, cfg, members, snap, loadRecords(st, []string{string(taskID)}))
			// Started even when building failed partway, as wisp resume does.
			startAgents(starts, &summary{}, runIn)
			if err != nil {
				return err
			}
			resumeDeps(st, nil).TagPanes(name)
			return nil
		},
		// LinkConversations links Claude's folders for the task's
		// conversations in from to folder, and to to when it isn't folder:
		// the agents of a lone worktree ran in it. Best effort: with no
		// conversation read, no folder is linked.
		LinkConversations: func(ctx context.Context, taskID task.ID, from, to, folder string) error {
			if err := policycheck.CheckWhy(ctx, policycheck.Migrate, string(taskID)); err != nil {
				return err
			}
			transcripts, _ := conversation.TranscriptsOf(st.DB, taskID.Qid())
			warnLinks(claude.LinkConversations(transcripts, from, folder))
			if to != folder {
				warnLinks(claude.LinkConversations(transcripts, from, to))
			}
			return nil
		},
		// Settings writes the task's .claude/settings.json in folder and
		// links its repos' skills there.
		Settings: func(ctx context.Context, taskID task.ID, folder string) error {
			if err := policycheck.CheckWhy(ctx, policycheck.Migrate, string(taskID)); err != nil {
				return err
			}
			writeTaskSettings(cfg, folder, os.Stderr)
			if members, err := task.Members(st, taskID); err == nil {
				resume.LinkSkills(os.Stderr, folder, members, true)
			} else {
				fmt.Fprintf(os.Stderr, "wisp: warning: not linking the task's skills: %v\n", err)
			}
			return nil
		},
	}
}

// warnLinks warns on stderr of each link to Claude's conversations that
// claude.LinkConversations couldn't make, a line each.
func warnLinks(err error) {
	if err == nil {
		return
	}
	for line := range strings.SplitSeq(err.Error(), "\n") {
		fmt.Fprintf(os.Stderr, "wisp: warning: %s\n", line)
	}
}
