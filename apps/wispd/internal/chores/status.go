package chores

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-status/report"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// StatusEvery is how often the status chore checks the panes.
const StatusEvery = 5 * time.Second

// agentsBudget is how long the status chore waits for `claude agents`.
const agentsBudget = 3 * time.Second

// Status is the status chore: the check, which brings statuses in line
// with Claude's own view (report.Check); the snapshots of the running
// sessions (snapshot.Capturer); and forgetting the resume command of an
// agent that exited (report.ClearExitedOwners). It reads tmux, ps and
// `claude agents` with no transaction open. Each field that reads or
// writes outside the store is a function, so a test gives its own.
type Status struct {
	Store *sqlite.Store
	Now   func() time.Time
	Logf  func(format string, args ...any)
	// ListPanes lists the panes of wispd's tmux server, and ReadPane reads
	// one, tags as tmux holds them; SetPaneTag sets a pane's @ws_pane, ClaimPaneTag sets it
	// unless the pane has one and gives the one it holds, and SetIcon sets
	// a window's @ws_icon. Focused gives the sessions a client looks at.
	ListPanes    func() ([]tmux.Pane, error)
	ReadPane     func(target string) (tmux.Pane, error)
	SetPaneTag   report.SetTag
	ClaimPaneTag report.Claim
	SetIcon      report.SetIcon
	Focused      func() map[string]bool
	// ListAgents runs `claude agents --json`; Procs reads the process
	// table, StartTimes when processes started.
	ListAgents func(ctx context.Context) ([]claude.Agent, error)
	Procs      func() ([]snapshot.Proc, error)
	StartTimes func(pids []int) map[int]string
	// ProjectsDir is where Claude Code keeps conversations.
	ProjectsDir string
	// Capture saves the snapshots, with the process table: snapshot's
	// Capturer, through the pane tags as Status reads them.
	Capture func(st *sqlite.Store, procs []snapshot.Proc)
	// Wake asks the consumers for a pass: the check's changes are events.
	Wake func()
	once once
	// runCheck runs the check; nil is report.Check.Run. Tests record it.
	runCheck func(st *sqlite.Store, c report.Check, now time.Time)
}

// Pass runs the chore once: the check, then the snapshots, then the
// resume commands of agents that exited.
func (s *Status) Pass(ctx context.Context) {
	logf := report.Logf(s.Logf)
	now := s.Now()
	// What `claude agents` says is as of when it was asked.
	readAt := s.Now()
	actx, cancel := context.WithTimeout(ctx, agentsBudget)
	agents, aerr := s.ListAgents(actx)
	cancel()
	procs, _ := s.Procs() // none when ps fails
	// A pane whose tags can't be read would look gone, and its agent end:
	// no check then.
	panes, err := report.LivePanes(s.Store.DB, s.ListPanes, s.SetPaneTag, logf)
	s.once.result(s.Logf, "listing the panes for the check", err)
	if err == nil {
		run := s.runCheck
		if run == nil {
			run = func(st *sqlite.Store, c report.Check, now time.Time) { c.Run(st, now) }
		}
		check := report.Check{
			Panes: panes, Agents: agents, AgentsOK: aerr == nil, ReadAt: readAt,
			Procs: procs, StartTimes: s.StartTimes, Focused: s.Focused,
			ProjectsDir: s.ProjectsDir, Tag: s.ClaimPaneTag, SetIcon: s.SetIcon, Logf: logf,
		}
		// The check skips such a listing; it is logged once while it lasts.
		s.once.result(s.Logf, "reading claude agents", check.MissedClaude())
		run(s.Store, check, now)
	}
	if s.Capture != nil {
		s.Capture(s.Store, procs)
	}
	panes, err = report.LivePanes(s.Store.DB, s.ListPanes, s.SetPaneTag, logf)
	s.once.result(s.Logf, "listing the panes for the resume commands", err)
	if err == nil {
		live := map[string]tmux.Pane{}
		for _, p := range panes {
			live[p.ID] = p
		}
		report.ClearExitedOwners(s.Store, procs, live, s.StartTimes, logf)
	}
	if s.Wake != nil {
		s.Wake()
	}
}

// Capturer is snapshot's Capturer for the status chore's store, reading
// and registering panes as the chore does.
func (s *Status) Capturer() snapshot.Capturer {
	logf := report.Logf(s.Logf)
	return snapshot.Capturer{
		Resolve: func(p tmux.Pane) (tmux.Pane, error) { return report.ResolveTags(s.Store.DB, p, s.SetPaneTag, logf) },
		Register: func(tmuxPane string) (string, error) {
			p, err := report.PaneInfo(s.Store.DB, tmuxPane, s.ReadPane, s.SetPaneTag, logf)
			if err != nil {
				return "", err
			}
			p, err = report.Register(s.Store.DB, p, s.ClaimPaneTag)
			return p.WsPane, err
		},
		Logf: s.Logf,
	}
}

// ClaudeAgents runs `claude agents --json` and reads its answer.
func ClaudeAgents(ctx context.Context) ([]claude.Agent, error) {
	out, err := claude.ListAgents(ctx)
	if err != nil {
		return nil, err
	}
	return claude.ParseAgents(out)
}

// ClaudeProjectsDir is where Claude Code keeps conversations: under
// $CLAUDE_CONFIG_DIR, else ~/.claude. wispd has the variable when
// install-hooks found it set (its plist copies it).
func ClaudeProjectsDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "projects")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "projects")
}
