package resume

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-agent/agent"
	agentconfig "wisp/lib/domain-agent/config"
	"wisp/lib/domain-agent/harness/claude"
	repoconfig "wisp/lib/domain-repo/config"
	sessionconfig "wisp/lib/domain-session/config"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/report"
	"wisp/lib/domain-status/status"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	claudegw "wisp/lib/gateway/claude"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Config is what a resume reads of config.toml: where tasks' folders are
// and their settings, each repo's setup, the session's windows and the
// agents restore may start. wispd reads it for each request, and
// converts it from its own.
type Config struct {
	Task    taskconfig.Section
	Repo    repoconfig.Section
	Session sessionconfig.Section
	Agent   agentconfig.Section
}

// Deps are what Rebuild, the resume workflow and the rest of this
// package work with: the store, the config, wisp's path (Exe), which
// windows that wait for setup and agents' lines run, Logf, for
// bookkeeping that failed and doesn't stop the rebuild, and Watch, which
// watches each agent the resume resumed (agent.Starts; none when nil).
// ListPanes and SetPaneTag are tmux's when nil; tests stand in for them.
type Deps struct {
	Store      *sqlite.Store
	Config     Config
	Exe        string
	Logf       func(format string, args ...any)
	Watch      agent.Watcher
	ListPanes  func() ([]tmux.Pane, error)
	SetPaneTag func(tmuxPane, id string) error
}

func (d Deps) logErr(what string, err error) {
	if err != nil && d.Logf != nil {
		d.Logf("%s: %v", what, err)
	}
}

func (d Deps) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	}
}

func (d Deps) listPanes() ([]tmux.Pane, error) {
	if d.ListPanes != nil {
		return d.ListPanes()
	}
	return tmux.ListPanes()
}

func (d Deps) setPaneTag(tmuxPane, id string) error {
	if d.SetPaneTag != nil {
		return d.SetPaneTag(tmuxPane, id)
	}
	return tmux.SetPaneOption(tmuxPane, pane.Tag, id)
}

// LivePanes lists every pane on the server, with its tags as qids
// (report.LivePanes).
func (d Deps) LivePanes() ([]tmux.Pane, error) {
	return report.LivePanes(d.Store.DB, d.listPanes, d.setPaneTag, d.logf)
}

// TagPanes registers every pane of a session wisp just built: each gets
// its @ws_pane and its row (report.Register). It can't fail what built
// the session: a pane it can't register is logged.
func (d Deps) TagPanes(name string) {
	panes, err := d.LivePanes()
	if err != nil {
		return
	}
	for _, p := range panes {
		if p.Session == name {
			_, err := d.RegisterPane(p.ID)
			d.logErr("registering pane "+p.ID, err)
		}
	}
}

// RegisterPane tags the pane target, in a wisp session, with @ws_pane
// and records it (report.Register). It gives the pane, with WsPane ""
// when it isn't in a wisp session.
func (d Deps) RegisterPane(target string) (tmux.Pane, error) {
	info, err := report.PaneInfo(d.Store.DB, target, tmux.PaneInfo, d.setPaneTag, d.logf)
	if err != nil {
		return info, err
	}
	claim := func(tmuxPane, id string) (string, error) { return tmux.ClaimPaneOption(tmuxPane, pane.Tag, id) }
	return report.Register(d.Store.DB, info, claim)
}

// Open opens the windows ws in the session name (session.Open), each agent
// window's command started through its harness (claude.StartCommand, with
// ctx's run's PATH), then registers the session's panes (TagPanes).
func (d Deps) Open(ctx context.Context, name string, ws []session.Window, tags session.Tags) error {
	wrapped := make([]session.Window, len(ws))
	for i, w := range ws {
		if w.Agent {
			w.Command = claude.StartCommand(ctx, w.Command, d.Exe)
		}
		wrapped[i] = w
	}
	err := session.Open(ctx, name, wrapped, tags)
	d.TagPanes(name)
	return err
}

// LayoutOf is the task's windows (session.Layout) for members, its
// worktrees: hasSetup says which repos' windows wait for setup.
func (d Deps) LayoutOf(members []*task.Worktree, hasSetup func(*task.Worktree) bool) []session.Window {
	var repos []session.Repo
	for _, m := range members {
		repos = append(repos, RepoOf(m, hasSetup(m)))
	}
	return session.Layout(session.Task{Folder: members[0].Folder, Exe: d.Exe}, repos, d.Config.Session, d.Config.Agent.IsAgent)
}

// RepoLayoutOf is one worktree's windows in its task (session.RepoLayout).
func (d Deps) RepoLayoutOf(w *task.Worktree, hasSetup bool) []session.Window {
	return session.RepoLayout(session.Task{Folder: w.Folder, Exe: d.Exe}, RepoOf(w, hasSetup), d.Config.Session, d.Config.Agent.IsAgent)
}

// RepoOf is w as its windows see it.
func RepoOf(w *task.Worktree, hasSetup bool) session.Repo {
	return session.Repo{Name: w.RepoName, Path: w.Path, Address: w.Address(), HasSetup: hasSetup}
}

// SessionEnv is what a task's session carries in its environment: its
// number, from ports. A task with none (0) gets nothing.
func SessionEnv(number int) map[string]string {
	if number == 0 {
		return nil
	}
	return map[string]string{"WISP_NUMBER": strconv.Itoa(number)}
}

// Number is a task's number, from ports: 0 before its first setup. name
// says whose number failed to read.
func Number(st *sqlite.Store, id task.ID, name string) (int, error) {
	number, err := ports.Number(st.DB, id.Qid())
	if err != nil {
		return 0, errs.New(errs.Internal, "reading %s's port number: %w", name, err)
	}
	return number, nil
}

// OpenSetupWindow opens w's setup window, which runs setup run id
// (runs.OpenWindow).
func (d Deps) OpenSetupWindow(w *task.Worktree, id runs.ID) error {
	return runs.OpenWindow(w.SessionName(), runs.WindowName(w.RepoName, w.InTask), w.Path, d.Exe, id, w.Address())
}

// beginSetup records a new setup run of m when its repo has a setup
// (BeginSetup), "" when it has none.
func (d Deps) beginSetup(m *task.Worktree) (runs.ID, error) {
	if len(d.Config.Repo.SetupFor(m.Repo)) == 0 {
		return "", nil
	}
	return BeginSetup(d.Store, m, d.logErr)
}

// BeginSetup records a new setup run of m (runs.Begin): resume, wisp setup
// and a setup window's retry begin one. The new run starts with no status,
// so the earlier runs' statuses go: a failed run's needs you would
// otherwise stay behind it. Failing that is logged through logErr.
func BeginSetup(st *sqlite.Store, m *task.Worktree, logErr func(what string, err error)) (runs.ID, error) {
	id, err := runs.Begin(st, &runs.Target{ID: m.ID, TaskID: m.TaskID.Qid(), Label: m.Qualified(), Path: m.Path})
	if err != nil {
		return "", err
	}
	logErr("clearing the statuses of earlier setup runs", status.ClearEarlierRuns(st, id.Qid()))
	return id, nil
}

// SetupEnv is what w's setup runs in: exec is the config's exec prefix,
// number the task's, from ports (Number).
func SetupEnv(exec string, w *task.Worktree, number int) scripts.Env {
	return scripts.Env{
		Name:          w.Name,
		Repo:          w.Repo,
		WorktreePath:  w.Path,
		SessionName:   w.SessionName(),
		Exec:          exec,
		Number:        number,
		TaskQID:       string(w.TaskID),
		TaskDisplayID: w.TaskID.DisplayID(),
	}
}

// Records reads every resume record of the given sessions, marking gone
// transcripts and the duplicates of a conversation.
func (d Deps) Records(sessionIDs []string) map[string]*agent.Record {
	st := d.Store
	recs := map[string]*agent.Record{}
	var list []*agent.Record
	for _, sid := range sessionIDs {
		rs, _ := agent.SessionResumes(st, qid.Qid(sid))
		for _, r := range rs {
			a, _ := agent.Get(st, r.PaneID)
			rec := &agent.Record{PaneID: r.PaneID, SessionID: a.SessionID, Command: r.Command, Cwd: r.Cwd,
				Tried: r.RestoreState != ""}
			if a.TranscriptPath != "" {
				if _, err := os.Stat(claudegw.TranscriptPath(a.TranscriptPath, a.SessionID)); err != nil {
					rec.TranscriptGone = true
				}
			}
			rec.Active = status.LastUsed(st, r.PaneID)
			recs[string(r.PaneID)] = rec
			list = append(list, rec)
		}
	}
	// Agents running now keep their conversations.
	isLive := d.LiveTest()
	running, _ := agent.Recorded(st)
	for _, r := range running {
		if recs[string(r.PaneID)] != nil || !isLive(r) {
			continue
		}
		if a, _ := agent.Get(st, r.PaneID); a.SessionID != "" {
			list = append(list, &agent.Record{PaneID: r.PaneID, SessionID: a.SessionID, Live: true})
		}
	}
	agent.Dedupe(list)
	return recs
}

// LiveTest lists tmux's panes once, and returns whether a recorded pane is
// one of them now: the same %N, carrying the same @ws_pane (a new tmux
// server reuses %N). With no tmux server, or no tmux binary, none is. When
// tmux runs but its panes can't be listed, every pane recorded at a %N
// counts as live: an agent taken for gone could have its conversation
// resumed twice, or its worktree moved under it.
func (d Deps) LiveTest() func(agent.Resume) bool {
	panes, err := d.LivePanes()
	switch {
	case tmux.Unavailable(err):
		return func(agent.Resume) bool { return false }
	case err != nil:
		d.logErr("listing tmux's panes", err)
		return func(r agent.Resume) bool { return r.TmuxPane != "" }
	}
	return func(r agent.Resume) bool {
		for _, p := range panes {
			if p.ID == r.TmuxPane && p.WsPane == string(r.PaneID) {
				return true
			}
		}
		return false
	}
}

// Rebuild creates a task's session that isn't running, for members, its
// worktrees: from its snapshot when it has one, else from [[windows]],
// laid out as session.Layout lays out a task. It tags it and reruns
// failed setup. Agents are returned, not started (agent.Starts). The
// session starts with ctx's run's environment, as one started from your
// shell would (session.Open).
func Rebuild(ctx context.Context, d Deps, members []*task.Worktree, snap *snapshot.Snapshot, recs map[string]*agent.Record) ([]agent.ToStart, error) {
	st := d.Store
	w := members[0]
	setups := map[*task.Worktree]runs.ID{}
	for _, m := range members {
		if runs.NeedsRerun(st, m.ID) {
			id, err := d.beginSetup(m)
			if err != nil {
				return nil, err
			}
			if id != "" {
				setups[m] = id
			}
		}
	}
	// Read after the setup runs begin: the first one gives the task its
	// number.
	number, err := Number(st, w.TaskID, w.SessionName())
	if err != nil {
		return nil, err
	}
	hasSetup := func(m *task.Worktree) bool { return len(d.Config.Repo.SetupFor(m.Repo)) > 0 }
	var starts []agent.ToStart
	if snap != nil && len(snap.Windows) > 0 {
		starts, err = d.rebuild(ctx, members, number, *snap, recs, hasSetup)
	} else {
		err = d.Open(ctx, w.SessionName(), d.LayoutOf(members, hasSetup), session.Tags{Task: w.TaskID.Qid(), Env: SessionEnv(number)})
	}
	if err != nil {
		return starts, err
	}
	if err := tmux.SetSessionOption(w.SessionName(), session.Tag, string(w.TaskID)); err != nil {
		return starts, err
	}
	for m, id := range setups {
		if err := d.OpenSetupWindow(m, id); err != nil {
			return starts, err
		}
	}
	return starts, nil
}

// windowOwner finds the task member a repo:window belongs to, and the
// window's name in the config; nil for the task's own windows.
func windowOwner(name string, members []*task.Worktree) (*task.Worktree, string) {
	if repo, base, ok := strings.Cut(name, ":"); ok {
		for _, m := range members {
			if m.RepoName == repo {
				return m, base
			}
		}
	}
	return nil, name
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// rebuild creates a session from its snapshot: its windows, splits and
// layouts, each pane tagged with its old @ws_pane, [[windows]] commands
// run, other commands typed but not run. The session carries the task's
// number. Agents are returned to start.
func (d Deps) rebuild(ctx context.Context, members []*task.Worktree, number int, snap snapshot.Snapshot, recs map[string]*agent.Record, hasSetup func(*task.Worktree) bool) (starts []agent.ToStart, retErr error) {
	st := d.Store
	w := members[0]
	name := w.SessionName()
	cfgWindows := map[string]string{}
	waits := map[string]bool{}
	for _, win := range d.Config.Session.Windows {
		cfgWindows[win.Name] = win.Command
		waits[win.Name] = win.WaitForSetup
	}
	// The session gets its @ws_session only once each pane has its old
	// @ws_pane. Until then tmux's hooks skip it: they'd give the new panes
	// ids of their own and save a snapshot of a half-built session.
	// Commands are typed after that, so an agent a [[windows]] command
	// starts finds its session tagged.
	type paneCommand struct {
		pane, text string
		run        bool // press Enter
	}
	var commands []paneCommand
	defer func() {
		fail := func(err error) {
			if retErr == nil {
				retErr = err
			}
		}
		if err := tmux.SetSessionOption(name, session.Tag, string(w.TaskID)); err != nil {
			fail(fmt.Errorf("tagging %s: %v", name, err))
		}
		for _, c := range commands {
			var err error
			if c.run {
				err = tmux.SendLine(c.pane, c.text)
			} else {
				err = tmux.TypeText(c.pane, c.text)
			}
			if err != nil {
				fail(fmt.Errorf("typing in %s: %v", c.pane, err))
			}
		}
	}()
	activeWindow := ""
	for wi, win := range snap.Windows {
		if len(win.Panes) == 0 {
			continue
		}
		// repo:window belongs to that repo: its worktree is the fallback
		// folder, its config window and setup apply. A snapshot from the old
		// layout, made before migrate, names its windows without the repo:
		// they're all its one worktree's.
		owner, base := windowOwner(win.Name, members)
		root := w.Folder
		if owner != nil {
			root = owner.Path
		} else if !w.InTask {
			owner = w
		}
		plans := make([]snapshot.Plan, len(win.Panes))
		for i, p := range win.Panes {
			// omp has no adapter yet, so it gets Claude's WithoutResume.
			start := agent.RestoreStart(recs[string(p.ID)], d.Config.Agent.Restore.Allow, claude.WithoutResume)
			plans[i] = snapshot.PlanPane(base, p, start, root, cfgWindows, exists)
		}
		var out string
		var err error
		if wi == 0 {
			opts := tmux.NewSessionOptions{Name: name, Window: win.Name, Dir: plans[0].Dir, Format: "#{window_id}\t#{pane_id}",
				Env: SessionEnv(number), Environ: stdio.Env(ctx)}
			if wd, ht := snapshot.LayoutSize(win.Layout); wd > 0 && ht > 0 {
				opts.Width, opts.Height = wd, ht
			}
			out, err = tmux.NewSession(opts)
			if err == nil {
				_, firstPane, _ := strings.Cut(out, "\t")
				err = session.KeepAgentOut(name, firstPane, plans[0].Dir)
			}
		} else {
			out, err = tmux.NewWindow(name, win.Name, plans[0].Dir, "#{window_id}\t#{pane_id}")
		}
		if err != nil {
			return starts, fmt.Errorf("creating %s:%s: %v", name, win.Name, err)
		}
		windowID, firstPane, _ := strings.Cut(out, "\t")
		tmuxPanes := []string{firstPane}
		for _, plan := range plans[1:] {
			id, err := tmux.SplitWindow(windowID, plan.Dir)
			if err != nil {
				return starts, fmt.Errorf("splitting %s:%s: %v", name, win.Name, err)
			}
			tmuxPanes = append(tmuxPanes, id)
		}
		if len(tmuxPanes) > 1 {
			_ = tmux.SelectLayout(windowID, win.Layout) // cosmetic: panes keep their default layout
		}
		activePane := ""
		for i, p := range win.Panes {
			tp := tmuxPanes[i]
			plan := plans[i]
			pid := string(p.ID)
			// The pane keeps its id, so a resumed agent keeps its agent:
			// restore reopens it when its task was stopped. An agent started
			// fresh is a new one, which its SessionStart starts. The old
			// process is gone: mark the record before the pane is live again,
			// so the 5-second check doesn't clear it as exited.
			if rec := recs[string(p.ID)]; rec != nil && plan.Kind == snapshot.Resume {
				_, err := agent.Start(st, p.ID, w.TaskID.Qid(), filepath.Base(rec.Command[0]), agent.SourceRestore, "")
				d.logErr("keeping the agent of "+pid, err)
			}
			switch plan.Kind {
			case snapshot.Resume:
				// Bookkeeping: a failed write is logged, and the rest of the
				// session is still rebuilt, as before.
				d.logErr("marking "+pid+" restored", agent.MarkRestore(st, p.ID, agent.RestoreTried))
			case snapshot.Fresh:
				d.logErr("clearing the resume of "+pid, agent.ClearResume(st, p.ID))
			}
			d.logErr("tagging pane "+tp, d.setPaneTag(tp, pid))
			d.logErr("registering "+pid, pane.Register(st, pane.Pane{ID: p.ID, SessionID: w.TaskID.Qid(), TmuxPane: tp, Window: windowID}))
			switch plan.Kind {
			case snapshot.Run:
				cmd := plan.Command
				if owner != nil && hasSetup(owner) && waits[base] {
					cmd = session.WaitCommand(d.Exe, owner.Address()) + " && " + cmd
				}
				commands = append(commands, paneCommand{pane: tp, text: cmd, run: true})
			case snapshot.Type:
				commands = append(commands, paneCommand{pane: tp, text: plan.Command})
			case snapshot.Resume, snapshot.Fresh:
				s := agent.ToStart{TmuxPane: tp, PaneID: pid, Plan: plan}
				if rec := recs[string(p.ID)]; rec != nil {
					s.Fresh = snapshot.Join(claude.WithoutResume(rec.Command))
					switch {
					case rec.Duplicate:
						s.Reason = "another pane has its conversation"
					case rec.TranscriptGone:
						s.Reason = "transcript gone"
					case rec.Tried:
						s.Reason = "an earlier restore failed"
					}
				}
				starts = append(starts, s)
			}
			if p.Active {
				activePane = tp
			}
		}
		if activePane != "" {
			_ = tmux.SelectPane(activePane) // cosmetic: focus
		}
		if win.Active {
			activeWindow = windowID
		}
	}
	if activeWindow != "" {
		_ = tmux.SelectWindow(activeWindow) // cosmetic: focus
	}
	return starts, nil
}
