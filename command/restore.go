package command

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"wisp/config"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// agentBatch is how many agents start at once on restore; each takes a
// second or two of CPU to start.
const agentBatch = 4

// shells are the programs a pane runs when nothing is in front.
var shells = map[string]bool{"zsh": true, "bash": true, "sh": true, "fish": true, "-zsh": true, "-bash": true}

// processes lists every process with its parent, state and arguments.
func processes() []snapshot.Proc {
	out, err := process.TableWithArgs()
	if err != nil {
		return nil
	}
	var procs []snapshot.Proc
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		procs = append(procs, snapshot.Proc{PID: pid, PPID: ppid, Stat: f[2], Args: strings.Join(f[3:], " ")})
	}
	return procs
}

// startTimes reads when each process started, in UTC and the C locale, so
// a reused pid isn't mistaken for the agent that had it, and a change of
// time zone or language doesn't make every agent look like another process.
func startTimes(pids []int) map[int]string {
	m := map[int]string{}
	if len(pids) == 0 {
		return m
	}
	ids := make([]string, len(pids))
	for i, p := range pids {
		ids[i] = strconv.Itoa(p)
	}
	out, _ := process.StartTimes(ids)
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		m[pid] = strings.Join(f[1:], " ")
	}
	return m
}

// captureSnapshots saves each running wisp session's snapshot when it
// changed, and marks stopped the sessions this tmux server lost.
func captureSnapshots(st *sqlite.Store, procs []snapshot.Proc) {
	server, err := tmux.DisplayMessage("", "#{start_time}")
	if err != nil || server == "" {
		return // tmux isn't running: the last snapshot stands
	}
	out, err := tmux.ListAllPanes(snapshotFormat)
	if err != nil {
		return
	}
	snaps := map[string]*snapshot.Snapshot{} // by wisp session id
	lastWindow := map[string]string{}        // the tmux window each session's last snapshot window came from
	live := map[qid.Qid]bool{}               // running sessions by id, so one renamed in tmux still runs
	var order []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 12 {
			continue
		}
		// A session whose tag can't be read would be marked stopped.
		p, err := resolveTags(st, tmux.Pane{ID: f[6], WsSession: f[1], WsPane: f[7]})
		if err != nil {
			logErr("reading the tags of pane "+f[6], err)
			return
		}
		sid, winID, winName, wsPane := p.WsSession, f[2], f[3], p.WsPane
		live[qid.Qid(sid)] = true
		if sid == "" || isSetupWindow(winName) {
			continue
		}
		if wsPane == "" {
			p, err := registerPane(st, f[6])
			if err != nil || p.WsPane == "" {
				continue
			}
			wsPane = p.WsPane
		}
		snap, ok := snaps[sid]
		if !ok {
			act, _ := strconv.ParseInt(f[11], 10, 64)
			snap = &snapshot.Snapshot{Server: server, Activity: time.Unix(act, 0).UTC()}
			snaps[sid] = snap
			order = append(order, sid)
		}
		if lastWindow[sid] != winID {
			snap.Windows = append(snap.Windows, snapshot.Window{Name: winName, Layout: f[4], Active: f[5] == "1"})
			lastWindow[sid] = winID
		}
		pid, _ := strconv.Atoi(f[9])
		w := &snap.Windows[len(snap.Windows)-1]
		w.Panes = append(w.Panes, snapshot.Pane{ID: pane.ID(wsPane), Dir: f[8], Command: snapshot.ForegroundCommand(pid, procs), Active: f[10] == "1"})
	}
	for _, sid := range order {
		_, err := snapshot.Save(st, qid.Qid(sid), *snaps[sid])
		logErr("saving the snapshot of "+sid, err)
	}
	logErr("marking sessions gone", snapshot.MarkGone(st, live, server))
}

// clearExitedOwners forgets the resume command of each live pane whose
// agent has exited while tmux runs, so a Claude you quit isn't revived.
func clearExitedOwners(st *sqlite.Store, procs []snapshot.Proc, live map[string]tmux.Pane) {
	recs, err := agent.Recorded(st)
	if err != nil {
		return
	}
	alive := map[int]bool{}
	for _, p := range procs {
		alive[p.PID] = true
	}
	var check []int
	for _, r := range recs {
		if lp, ok := live[r.TmuxPane]; ok && lp.WsPane == string(r.PaneID) && r.OwnerPID > 0 && alive[r.OwnerPID] {
			check = append(check, r.OwnerPID)
		}
	}
	started := startTimes(check)
	for _, r := range recs {
		lp, ok := live[r.TmuxPane]
		if !ok || lp.WsPane != string(r.PaneID) || r.OwnerPID == 0 {
			continue // the pane isn't live: tmux may have died with it
		}
		now, read := started[r.OwnerPID]
		if !read && alive[r.OwnerPID] {
			continue // it exited after ps -A, perhaps with its pane: the next check tells
		}
		if !alive[r.OwnerPID] || (r.OwnerStarted != "" && !sameStart(r.OwnerStarted, now)) {
			logErr("clearing the resume of "+string(r.PaneID), agent.ClearResume(st, r.PaneID))
		}
	}
}

// keepRestore is the status check's part in restore: it saves snapshots
// and forgets the resume commands of agents that exited.
func keepRestore(st *sqlite.Store) {
	procs := processes()
	captureSnapshots(st, procs)
	panes, err := livePanes(st)
	if err != nil {
		return
	}
	live := map[string]tmux.Pane{}
	for _, p := range panes {
		live[p.ID] = p
	}
	clearExitedOwners(st, procs, live)
}

// RunSnapshot is `wisp snapshot`, which tmux hooks run when windows and
// panes come, go or are renamed. Agents may run it: it only records what
// tmux shows. Stage 7's caller check scopes it.
func RunSnapshot(args []string) error {
	st, err := quietStore()
	if err != nil {
		return nil // a background command: it has no one to tell
	}
	defer st.Close()
	captureSnapshots(st, processes())
	return nil
}

// recordClaude records `claude --resume <id>` for the pane on SessionStart.
// Subagents and -p runs aren't recorded.
func recordClaude(st *sqlite.Store, target string, in claude.Input) {
	if in.AgentType != "" || in.SessionID == "" {
		return
	}
	p, err := registerPane(st, target)
	if err != nil || p.WsPane == "" {
		return
	}
	// ps gives a command line, not argv: an argument with a space in it
	// comes back split.
	owner, args := claudeh.AgentArgs(os.Getppid(), p.PID, processes())
	if owner == 0 {
		return
	}
	cmd, ok := claudeh.ClaudeResume(args, in.SessionID)
	if !ok {
		return
	}
	cwd := in.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	logErr("recording the resume command", agent.SetResume(st, pane.ID(p.WsPane), agent.Resume{
		Command: cmd, Cwd: cwd, OwnerPID: owner, OwnerStarted: startTimes([]int{owner})[owner],
	}))
}

const setResumeUsage = "usage: wisp pane set-resume [--pid <owner>] [--cwd <dir>] -- <command…>\n       wisp pane set-resume --clear"

// setResume is `wisp pane set-resume [--pid <owner>] [--cwd <dir>] -- <command…>`
// and `wisp pane set-resume --clear`, for agents to record their own resume
// command.
func setResume(target string, args []string) error {
	usage := errs.UsageText(setResumeUsage)
	clear := false
	owner := 0
	cwd, _ := os.Getwd()
	var cmd []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--clear":
			clear = true
		case "--pid", "--cwd":
			if i+1 >= len(args) {
				return usage
			}
			if args[i] == "--pid" {
				n, err := strconv.Atoi(args[i+1])
				if err != nil {
					return usage
				}
				owner = n
			} else {
				cwd = args[i+1]
			}
			i++
		case "--":
			cmd = args[i+1:]
			i = len(args)
		default:
			return usage
		}
	}
	if target == "" {
		// No --pane here: without --pid the owner is found from the
		// processes above this one, so set-resume runs inside the agent's pane.
		return errs.New(errs.NotFound, "not in a tmux pane (no $TMUX_PANE); run set-resume from the agent's pane")
	}
	if !clear && len(cmd) == 0 {
		return usage
	}
	st, err := quietStore()
	if err != nil {
		return err
	}
	defer st.Close()
	p, err := registerPane(st, target)
	if err != nil {
		return err
	}
	if p.WsPane == "" {
		return nil // not a wisp session
	}
	if clear {
		return agent.DeclineResume(st, pane.ID(p.WsPane))
	}
	// A harness recording its own resume command is the pane's agent.
	if _, err := agent.Start(st, pane.ID(p.WsPane), qid.Qid(p.WsSession), filepath.Base(cmd[0]), agent.SourceHook, ""); err != nil {
		return err
	}
	if owner == 0 {
		owner, _ = claudeh.AgentArgs(os.Getppid(), p.PID, processes()) // the agent that ran this command
	}
	return agent.SetResume(st, pane.ID(p.WsPane), agent.Resume{
		Command: cmd, Cwd: cwd, OwnerPID: owner, OwnerStarted: startTimes([]int{owner})[owner],
	})
}

// agentStart is an agent to start once its session is built.
type agentStart struct {
	tmuxPane string
	paneID   string
	plan     snapshot.Plan
	fresh    string // the command to start fresh if a resume fails
	reason   string // why it starts fresh, for the summary
}

// summary counts what a restore did.
type summary struct {
	sessions, resumed int
	fresh             []string
	skipped           []string // not built
	problems          []string // built, but something failed along the way
}

func (s summary) String() string {
	out := fmt.Sprintf("%d %s, %d %s resumed", s.sessions, plural(s.sessions, "session", "sessions"), s.resumed, plural(s.resumed, "agent", "agents"))
	if n := len(s.fresh); n > 0 {
		out += fmt.Sprintf(", %d started fresh (%s)", n, strings.Join(s.fresh, "; "))
	}
	if len(s.skipped) > 0 {
		out += "\nskipped: " + strings.Join(s.skipped, "; ")
	}
	if len(s.problems) > 0 {
		out += "\nproblems: " + strings.Join(s.problems, "; ")
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// loadRecords reads every resume record of the given sessions, marking
// gone transcripts and the duplicates of a conversation.
func loadRecords(st *sqlite.Store, sessionIDs []string) map[string]*agent.Record {
	recs := map[string]*agent.Record{}
	var list []*agent.Record
	for _, sid := range sessionIDs {
		rs, _ := agent.SessionResumes(st, qid.Qid(sid))
		for _, r := range rs {
			a, _ := agent.Get(st, r.PaneID)
			rec := &agent.Record{PaneID: r.PaneID, SessionID: a.SessionID, Command: r.Command, Cwd: r.Cwd,
				Tried: r.RestoreState != ""}
			if a.TranscriptPath != "" {
				if _, err := os.Stat(a.TranscriptPath); err != nil {
					rec.TranscriptGone = true
				}
			}
			rec.Active = status.LastUsed(st, r.PaneID)
			recs[string(r.PaneID)] = rec
			list = append(list, rec)
		}
	}
	// Agents running now keep their conversations.
	isLive := liveTest(st)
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

// liveTest lists tmux's panes once, and returns whether a recorded pane is
// one of them now: the same %N, carrying the same @ws_pane (a new tmux
// server reuses %N). With no tmux server, or no tmux binary, none is. When
// tmux runs but its panes can't be listed, every pane recorded at a %N
// counts as live: an agent taken for gone could have its conversation
// resumed twice, or its worktree moved under it.
func liveTest(st *sqlite.Store) func(agent.Resume) bool {
	panes, err := livePanes(st)
	switch {
	case errors.Is(err, tmux.ErrNoServer), errors.Is(err, exec.ErrNotFound):
		return func(agent.Resume) bool { return false }
	case err != nil:
		logErr("listing tmux's panes", err)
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

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// rebuild creates a session from its snapshot: its windows, splits and
// layouts, each pane tagged with its old @ws_pane, [[windows]] commands
// run, other commands typed but not run. The session carries the task's
// number. Agents are returned to start.
func rebuild(st *sqlite.Store, cfg *config.Config, members []*task.Worktree, number int, snap snapshot.Snapshot, recs map[string]*agent.Record, hasSetup func(*task.Worktree) bool) (starts []agentStart, retErr error) {
	w := members[0]
	name := w.SessionName()
	cfgWindows := map[string]string{}
	waits := map[string]bool{}
	for _, win := range cfg.Windows {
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
		if err := setSessionTag(name, w.TaskID); err != nil {
			fail(fmt.Errorf("tagging %s: %v", name, err))
		}
		for _, c := range commands {
			var err error
			if c.run {
				err = runIn(c.pane, c.text)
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
			start := agent.RestoreStart(recs[string(p.ID)], cfg.Restore.Allow, claudeh.WithoutResume)
			plans[i] = snapshot.PlanPane(base, p, start, root, cfgWindows, exists)
		}
		var out string
		var err error
		if wi == 0 {
			opts := tmux.NewSessionOptions{Name: name, Window: win.Name, Dir: plans[0].Dir, Format: "#{window_id}\t#{pane_id}", Env: sessionEnv(number)}
			if wd, ht := snapshot.LayoutSize(win.Layout); wd > 0 && ht > 0 {
				opts.Width, opts.Height = wd, ht
			}
			out, err = tmux.NewSession(opts)
			if err == nil {
				_, firstPane, _ := strings.Cut(out, "\t")
				err = keepAgentOut(name, firstPane, plans[0].Dir)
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
				logErr("keeping the agent of "+pid, err)
			}
			switch plan.Kind {
			case snapshot.Resume:
				// Bookkeeping: a failed write is logged, and the rest of the
				// session is still rebuilt, as before.
				logErr("marking "+pid+" restored", agent.MarkRestore(st, p.ID, agent.RestoreTried))
			case snapshot.Fresh:
				logErr("clearing the resume of "+pid, agent.ClearResume(st, p.ID))
			}
			logErr("tagging pane "+tp, setPaneTag(tp, pid))
			logErr("registering "+pid, pane.Register(st, pane.Pane{ID: p.ID, SessionID: w.TaskID.Qid(), TmuxPane: tp, Window: windowID}))
			switch plan.Kind {
			case snapshot.Run:
				cmd := plan.Command
				if owner != nil && hasSetup(owner) && waits[base] {
					cmd = shellQuote(process.Self()) + " setup --wait " + shellQuote(owner.Address()) + " && " + cmd
				}
				commands = append(commands, paneCommand{pane: tp, text: cmd, run: true})
			case snapshot.Type:
				commands = append(commands, paneCommand{pane: tp, text: plan.Command})
			case snapshot.Resume, snapshot.Fresh:
				s := agentStart{tmuxPane: tp, paneID: pid, plan: plan}
				if rec := recs[string(p.ID)]; rec != nil {
					s.fresh = snapshot.Join(claudeh.WithoutResume(rec.Command))
					switch {
					case rec.Duplicate:
						s.reason = "another pane has its conversation"
					case rec.TranscriptGone:
						s.reason = "transcript gone"
					case rec.Tried:
						s.reason = "an earlier restore failed"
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

// startAgents starts agents agentBatch at a time. Each resumed one (marked
// tried by rebuild) is watched: if it exits within a few seconds, the pane gets
// a fresh agent and the record is marked failed, so a crash never loops.
func startAgents(st *sqlite.Store, starts []agentStart, sum *summary) {
	for i, s := range starts {
		if i > 0 && i%agentBatch == 0 {
			time.Sleep(2 * time.Second)
		}
		if err := runIn(s.tmuxPane, s.plan.Command); err != nil {
			sum.problems = append(sum.problems, fmt.Sprintf("starting the agent in %s: %v", s.tmuxPane, err))
			continue
		}
		if s.plan.Kind == snapshot.Resume {
			sum.resumed++
			_ = process.SpawnDetached([]string{process.Self(), "_watch-agent", s.paneID, s.tmuxPane, s.fresh}) // best effort
		} else {
			sum.fresh = append(sum.fresh, s.reason)
		}
	}
}

// RunWatchAgent is `wisp _watch-agent <pane id> <%N> <fresh command>`.
// Agents may run it: it only watches a pane wisp restored, and records
// what its agent does. Stage 7's caller check scopes it.
func RunWatchAgent(args []string) error {
	if len(args) != 3 {
		return errs.Quiet(errs.Usage)
	}
	foreground := func() (string, error) {
		return tmux.DisplayMessage(args[1], "#{pane_current_command}")
	}
	if !resumeFailed(foreground, time.Now, time.Sleep) {
		return nil
	}
	st, err := quietStore()
	if err != nil {
		return nil // a background command: it has no one to tell
	}
	defer st.Close()
	markResumeFailed(st, args[0], args[1], args[2])
	return nil
}

// markResumeFailed marks a pane's restore failed, unless its agent was
// re-recorded since, and starts fresh in it when there's a fresh command.
// arg is the pane id _watch-agent was given, a display id when a build from
// before migration 16 started it.
func markResumeFailed(st *sqlite.Store, arg, tmuxPane, fresh string) {
	paneID, err := paneArg(st, arg)
	if err != nil || paneID == "" {
		return // it's gone
	}
	if r, _ := agent.GetResume(st, pane.ID(paneID)); r.RestoreState != agent.RestoreTried {
		return // re-recorded since: the resume worked
	}
	logErr("marking the restore failed", agent.MarkRestore(st, pane.ID(paneID), agent.RestoreFailed))
	if fresh != "" {
		logErr("starting a fresh agent", runIn(tmuxPane, fresh))
	}
}

const (
	// agentStartLimit is how long a resumed agent may take to start: on
	// resume --all, dozens of shells start at once.
	agentStartLimit = 30 * time.Second
	// agentGrace: a resumed agent back at the shell this soon failed.
	agentGrace = 2 * time.Second
	watchEvery = 200 * time.Millisecond
)

// resumeFailed watches a pane whose agent's resume command was just typed.
// The agent failed when it never leaves the shell within agentStartLimit,
// or is back at the shell within agentGrace of starting; either way the
// pane is at a shell then. foreground reads the pane's foreground command;
// an error means the pane is gone.
func resumeFailed(foreground func() (string, error), now func() time.Time, sleep func(time.Duration)) bool {
	atShell := func() (shell, gone bool) {
		cur, err := foreground()
		return err == nil && shells[cur], err != nil
	}

	deadline := now().Add(agentStartLimit)
	for {
		shell, gone := atShell()
		if gone {
			return false
		}
		if !shell {
			break // the agent started
		}
		if now().After(deadline) {
			return true // it never started, or exited before it was seen
		}
		sleep(watchEvery)
	}

	deadline = now().Add(agentGrace)
	for now().Before(deadline) {
		sleep(watchEvery)
		shell, gone := atShell()
		if gone {
			return false
		}
		if shell {
			return true
		}
	}
	return false
}

// restorable lists the sessions that were running when tmux died: they
// have a snapshot from the server that died last, weren't stopped or
// archived, and aren't running now.
func restorable(st *sqlite.Store) (map[qid.Qid]snapshot.Snapshot, map[string][]*task.Worktree, []string) {
	sessions, _ := session.All(st)
	saved, _ := snapshot.All(st)
	current, _ := tmux.DisplayMessage("", "#{start_time}")
	lastDead := snapshot.LastDeadServer(saved, current)
	all, _ := task.List(st)
	byTask := map[task.ID][]*task.Worktree{}
	for _, w := range all {
		byTask[w.TaskID] = append(byTask[w.TaskID], w)
	}
	snaps := map[qid.Qid]snapshot.Snapshot{}
	ws := map[string][]*task.Worktree{}
	var skipped []string
	for _, s := range sessions {
		snap, ok := saved[s.ID]
		listed := byTask[task.ID(s.ID)]
		if !ok || s.Stopped || snap.Server != lastDead || len(listed) == 0 || task.Archived(worktreeRows(listed)) {
			continue
		}
		w := listed[0] // any of them: they share the task's session name
		if tmux.SessionExists(s.Name) || tmux.SessionWithID(string(s.ID)) != "" {
			continue // running, perhaps under a name you gave it in tmux
		}
		members, _ := task.Members(st, task.ID(s.ID))
		if gone := goneWorktrees(members); gone != "" {
			skipped = append(skipped, w.SessionName()+": worktree gone ("+gone+")")
			continue
		}
		snaps[s.ID] = snap
		ws[string(s.ID)] = members
	}
	return snaps, ws, skipped
}

// resumeAll is `wisp resume --all`: it rebuilds the sessions running when
// tmux died, most recently active first, starts their agents a few at a
// time, switches to the latest and prints a summary.
func resumeAll(noAttach bool) error {
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	held := settleRestorable(st)
	snaps, ws, skipped := restorable(st)
	// A task a parked or busy run holds is skipped (Decision 29).
	for _, sid := range slices.Sorted(maps.Keys(held)) {
		if _, ok := ws[sid]; ok {
			skipped = append(skipped, held[sid])
			delete(snaps, qid.Qid(sid))
			delete(ws, sid)
		}
	}
	// Records from the old layout come back once wisp migrate moves them.
	var old []string
	for sid, members := range ws {
		if err := refuseOldLayout(cfg, target{Task: &task.Task{Name: members[0].SessionName()}, Members: members}); err != nil {
			old = append(old, err.Error())
			delete(snaps, qid.Qid(sid))
			delete(ws, sid)
		}
	}
	sort.Strings(old)
	skipped = append(skipped, old...)
	sum := summary{skipped: skipped}
	if len(snaps) == 0 {
		fmt.Println("wisp: no sessions to restore")
		if len(skipped) > 0 {
			fmt.Println(sum)
		}
		return nil
	}
	var order []string
	for _, sid := range snapshot.Order(snaps) {
		order = append(order, string(sid))
	}
	recs := loadRecords(st, order)
	var starts []agentStart
	for _, sid := range order {
		members := ws[sid]
		snap := snaps[qid.Qid(sid)]
		s, err := buildSession(st, cfg, members, &snap, recs)
		starts = append(starts, s...)
		switch name := members[0].SessionName(); {
		case err != nil && !tmux.SessionExists(name):
			sum.skipped = append(sum.skipped, name+": "+err.Error())
		case err != nil:
			sum.sessions++
			sum.problems = append(sum.problems, name+": "+err.Error())
		default:
			sum.sessions++
		}
	}
	startAgents(st, starts, &sum)
	fmt.Println("wisp:", sum)
	if noAttach {
		return nil
	}
	first := firstRestored(order, ws)
	if first == "" {
		return nil
	}
	if err := tmux.AttachOrSwitch(first); err != nil {
		return errs.New(errs.Internal, "failed to attach to tmux session: %w", err)
	}
	return nil
}

// settleRestorable meets the run that holds each task resume --all would
// restore (meetTaskHolder), as the user: one cut short is finished first,
// which may change what is restorable. It gives, by task, why a task a
// parked or busy run holds is skipped.
func settleRestorable(st *sqlite.Store) map[string]string {
	_, ws, _ := restorable(st)
	by := currentActor(st)
	held := map[string]string{}
	for sid, members := range ws {
		if _, err := meetTaskHolder(st, by, task.ID(sid)); err != nil {
			held[sid] = skipLine(members[0].SessionName(), err)
		}
	}
	return held
}

// skipLine says why a task is skipped. The busy, parked and conflict
// errors already start with the task's name; any other error doesn't.
func skipLine(name string, err error) string {
	if strings.HasPrefix(err.Error(), name+" ") {
		return err.Error()
	}
	return name + ": " + err.Error()
}

// firstRestored is the most recently active session resume --all brought
// back, "" when it brought none: one it skipped doesn't exist.
func firstRestored(order []string, ws map[string][]*task.Worktree) string {
	for _, sid := range order {
		if name := ws[sid][0].SessionName(); tmux.SessionExists(name) {
			return name
		}
	}
	return ""
}

// buildSession creates a task's session that isn't running: from its
// snapshot when it has one, else from [[windows]], laid out as taskWindows
// lays out a task. It tags it and reruns failed setup. Agents are returned,
// not started.
func buildSession(st *sqlite.Store, cfg *config.Config, members []*task.Worktree, snap *snapshot.Snapshot, recs map[string]*agent.Record) ([]agentStart, error) {
	w := members[0]
	runs := map[*task.Worktree]int64{}
	for _, m := range members {
		if setupruns.NeedsRerun(st, m.ID) {
			id, err := beginSetup(st, cfg, m)
			if err != nil {
				return nil, err
			}
			runs[m] = id
		}
	}
	// Read after the setup runs begin: the first one gives the task its
	// number.
	number, err := taskNumber(st, w.TaskID, w.SessionName())
	if err != nil {
		return nil, err
	}
	hasSetup := func(m *task.Worktree) bool { return len(cfg.SetupFor(m.Repo)) > 0 }
	var starts []agentStart
	if snap != nil && len(snap.Windows) > 0 {
		starts, err = rebuild(st, cfg, members, number, *snap, recs, hasSetup)
	} else {
		err = openWindows(w.SessionName(), w.TaskID, sessionEnv(number), taskWindows(cfg, members, process.Self(), hasSetup))
	}
	if err != nil {
		return starts, err
	}
	if err := setSessionTag(w.SessionName(), w.TaskID); err != nil {
		return starts, err
	}
	for m, id := range runs {
		if id != 0 {
			if err := openSetupWindow(m, id); err != nil {
				return starts, err
			}
		}
	}
	return starts, nil
}

// runIn types a command into a pane and runs it.
func runIn(pane, cmd string) error {
	return tmux.SendLine(pane, cmd)
}

// goneWorktrees names the worktrees whose folder is gone.
func goneWorktrees(members []*task.Worktree) string {
	var gone []string
	for _, m := range members {
		if !exists(m.Path) {
			gone = append(gone, m.Qualified())
		}
	}
	return strings.Join(gone, ", ")
}

// startLayout is how ps prints lstart, with its spaces collapsed.
const startLayout = "Mon Jan 2 15:04:05 2006"

// sameStart reports whether a recorded start time is now's, a UTC start
// time from startTimes. Records from before start times were UTC hold
// local time, and match when they're the same moment.
func sameStart(recorded, now string) bool {
	if recorded == now {
		return true
	}
	t, err := time.ParseInLocation(startLayout, now, time.UTC)
	return err == nil && t.In(time.Local).Format(startLayout) == recorded
}

// worktreeRows is each worktree's own record, as task.Archived takes it.
func worktreeRows(ws []*task.Worktree) []worktree.Worktree {
	rows := make([]worktree.Worktree, len(ws))
	for i, w := range ws {
		rows[i] = w.WorktreeRow()
	}
	return rows
}
