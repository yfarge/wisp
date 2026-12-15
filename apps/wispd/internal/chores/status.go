package chores

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"wisp/lib/common/proc"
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
// writes outside the store is a function, so a test gives its own; those
// that run tmux or ps take the pass's context, which kills them once it
// ends, so a hung tmux neither holds the pass nor outlives wispd.
type Status struct {
	Store *sqlite.Store
	Now   func() time.Time
	Logf  func(format string, args ...any)
	// ListPanes lists the panes of wispd's tmux server, and ReadPane reads
	// one, tags as tmux holds them; SetPaneTag sets a pane's @ws_pane, ClaimPaneTag sets it
	// unless the pane has one and gives the one it holds, and SetIcon sets
	// a window's @ws_icon. Focused gives the sessions a client looks at.
	// ReadPane alone takes no context: only the Capturer's Register uses
	// it.
	ListPanes    func(ctx context.Context) ([]tmux.Pane, error)
	ReadPane     func(target string) (tmux.Pane, error)
	SetPaneTag   func(ctx context.Context, tmuxPane, id string) error
	ClaimPaneTag func(ctx context.Context, tmuxPane, id string) (string, error)
	SetIcon      func(ctx context.Context, window, icon string) error
	Focused      func(ctx context.Context) map[string]bool
	// ListAgents runs `claude agents --json`; Procs reads the process
	// table, StartTimes when processes started.
	ListAgents func(ctx context.Context) ([]claude.Agent, error)
	Procs      func(ctx context.Context) ([]proc.Proc, error)
	StartTimes func(ctx context.Context, pids []int) map[int]string
	// ProjectsDir is where Claude Code keeps conversations.
	ProjectsDir string
	// Capture saves the snapshots, with the process table: snapshot's
	// Capturer, through the pane tags as Status reads them.
	Capture func(ctx context.Context, st *sqlite.Store, procs []proc.Proc)
	// Wake asks the consumers for a pass: the check's changes are events.
	Wake func()
	once once
	// runCheck runs the check; nil is report.Check.Run. Tests record it.
	runCheck func(st *sqlite.Store, c report.Check, now time.Time)
}

// Pass runs the chore once: the check, then the snapshots, then the
// resume commands of agents that exited. Its tmux and ps calls end with
// ctx. Once ctx has ended, it runs neither the check nor the resume
// commands, and logs nothing: their own reads would be cut short, and a
// check run on them could store wrong statuses (a done pane you look at
// as done, not idle).
func (s *Status) Pass(ctx context.Context) {
	logf := report.Logf(s.Logf)
	t := s.with(ctx)
	now := s.Now()
	// What `claude agents` says is as of when it was asked.
	readAt := s.Now()
	actx, cancel := context.WithTimeout(ctx, agentsBudget)
	agents, aerr := s.ListAgents(actx)
	cancel()
	procs, _ := s.Procs(ctx) // none when ps fails
	// A pane whose tags can't be read would look gone, and its agent end:
	// no check then.
	panes, err := report.LivePanes(s.Store.DB, t.listPanes, t.setTag, logf)
	if ctx.Err() != nil {
		return // wispd stops
	}
	s.once.result(s.Logf, "listing the panes for the check", err)
	if err == nil {
		run := s.runCheck
		if run == nil {
			run = func(st *sqlite.Store, c report.Check, now time.Time) { c.Run(st, now) }
		}
		check := report.Check{
			Panes: panes, Agents: agents, AgentsOK: aerr == nil, ReadAt: readAt,
			Procs: procs, StartTimes: t.startTimes, Focused: t.focused,
			ProjectsDir: s.ProjectsDir, Tag: t.claim, SetIcon: t.setIcon, Logf: logf,
		}
		// The check skips such a listing; it is logged once while it lasts.
		s.once.result(s.Logf, "reading claude agents", check.MissedClaude())
		run(s.Store, check, now)
	}
	if s.Capture != nil {
		s.Capture(ctx, s.Store, procs)
	}
	panes, err = report.LivePanes(s.Store.DB, t.listPanes, t.setTag, logf)
	if ctx.Err() != nil {
		return // wispd stops
	}
	s.once.result(s.Logf, "listing the panes for the resume commands", err)
	if err == nil {
		live := map[string]tmux.Pane{}
		for _, p := range panes {
			live[p.ID] = p
		}
		report.ClearExitedOwners(s.Store, procs, live, t.startTimes, logf)
	}
	if s.Wake != nil {
		s.Wake()
	}
}

// calls are the status chore's tmux and ps calls with ctx given, in the
// shapes report takes.
type calls struct {
	listPanes  func() ([]tmux.Pane, error)
	setTag     report.SetTag
	claim      report.Claim
	setIcon    report.SetIcon
	focused    func() map[string]bool
	startTimes func(pids []int) map[int]string
}

func (s *Status) with(ctx context.Context) calls {
	return calls{
		listPanes:  func() ([]tmux.Pane, error) { return s.ListPanes(ctx) },
		setTag:     func(tmuxPane, id string) error { return s.SetPaneTag(ctx, tmuxPane, id) },
		claim:      func(tmuxPane, id string) (string, error) { return s.ClaimPaneTag(ctx, tmuxPane, id) },
		setIcon:    func(window, icon string) error { return s.SetIcon(ctx, window, icon) },
		focused:    func() map[string]bool { return s.Focused(ctx) },
		startTimes: func(pids []int) map[int]string { return s.StartTimes(ctx, pids) },
	}
}

// Capturer is snapshot's Capturer for the status chore's store, reading
// and registering panes as the chore does. It serves the runs too, so
// its tmux calls take no context.
func (s *Status) Capturer() snapshot.Capturer {
	logf := report.Logf(s.Logf)
	t := s.with(context.Background())
	return snapshot.Capturer{
		Resolve: func(p tmux.Pane) (tmux.Pane, error) { return report.ResolveTags(s.Store.DB, p, t.setTag, logf) },
		Register: func(tmuxPane string) (string, error) {
			p, err := report.PaneInfo(s.Store.DB, tmuxPane, s.ReadPane, t.setTag, logf)
			if err != nil {
				return "", err
			}
			p, err = report.Register(s.Store.DB, p, t.claim)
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
