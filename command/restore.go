package command

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wisp/claude"
	"wisp/config"
	"wisp/hook"
	"wisp/restore"
	"wisp/session"
	"wisp/setup"
	"wisp/status"
	"wisp/store"
	"wisp/task"
	"wisp/tmux"
)

// agentBatch is how many agents start at once on restore; each takes a
// second or two of CPU to start.
const agentBatch = 4

// shells are the programs a pane runs when nothing is in front.
var shells = map[string]bool{"zsh": true, "bash": true, "sh": true, "fish": true, "-zsh": true, "-bash": true}

// processes lists every process with its parent, state and arguments.
func processes() []restore.Proc {
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=,stat=,args=").Output()
	if err != nil {
		return nil
	}
	var procs []restore.Proc
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		procs = append(procs, restore.Proc{PID: pid, PPID: ppid, Stat: f[2], Args: strings.Join(f[3:], " ")})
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
	cmd := exec.Command("ps", "-o", "pid=,lstart=", "-p", strings.Join(ids, ","))
	cmd.Env = append(os.Environ(), "TZ=UTC", "LC_ALL=C")
	out, _ := cmd.Output()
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

const snapshotFormat = "#{session_name}\t#{@ws_session}\t#{window_id}\t#{window_name}\t#{window_layout}\t#{window_active}\t" +
	"#{pane_id}\t#{@ws_pane}\t#{pane_current_path}\t#{pane_pid}\t#{pane_active}\t#{session_activity}"

// captureSnapshots saves each running wisp session's snapshot when it
// changed, and marks stopped the sessions this tmux server lost.
func captureSnapshots(st *store.Store, procs []restore.Proc) {
	server, err := tmux.Output("display-message", "-p", "#{start_time}")
	if err != nil || server == "" {
		return // tmux isn't running: the last snapshot stands
	}
	out, err := tmux.Output("list-panes", "-a", "-F", snapshotFormat)
	if err != nil {
		return
	}
	snaps := map[string]*restore.Snapshot{} // by wisp session id
	lastWindow := map[string]string{}       // the tmux window each session's last snapshot window came from
	live := map[string]bool{}               // running sessions by id, so one renamed in tmux still runs
	var order []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 12 {
			continue
		}
		sid, winID, winName, wsPane := f[1], f[2], f[3], f[7]
		live[sid] = true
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
			snap = &restore.Snapshot{Server: server, Activity: time.Unix(act, 0).UTC()}
			snaps[sid] = snap
			order = append(order, sid)
		}
		if lastWindow[sid] != winID {
			snap.Windows = append(snap.Windows, restore.Window{Name: winName, Layout: f[4], Active: f[5] == "1"})
			lastWindow[sid] = winID
		}
		pid, _ := strconv.Atoi(f[9])
		w := &snap.Windows[len(snap.Windows)-1]
		w.Panes = append(w.Panes, restore.Pane{ID: wsPane, Dir: f[8], Command: restore.ForegroundCommand(pid, procs), Active: f[10] == "1"})
	}
	for _, sid := range order {
		_, err := session.Save(st, sid, *snaps[sid])
		logErr("saving the snapshot of "+sid, err)
	}
	logErr("marking sessions gone", session.MarkGone(st, live, server))
}

// clearExitedOwners forgets the resume command of each live pane whose
// agent has exited while tmux runs, so a Claude you quit isn't revived.
func clearExitedOwners(st *store.Store, procs []restore.Proc, live map[string]tmux.Pane) {
	recs, err := status.Recorded(st)
	if err != nil {
		return
	}
	alive := map[int]bool{}
	for _, p := range procs {
		alive[p.PID] = true
	}
	var check []int
	for _, r := range recs {
		if lp, ok := live[r.TmuxPane]; ok && lp.WsPane == r.PaneID && r.OwnerPID > 0 && alive[r.OwnerPID] {
			check = append(check, r.OwnerPID)
		}
	}
	started := startTimes(check)
	for _, r := range recs {
		lp, ok := live[r.TmuxPane]
		if !ok || lp.WsPane != r.PaneID || r.OwnerPID == 0 {
			continue // the pane isn't live: tmux may have died with it
		}
		now, read := started[r.OwnerPID]
		if !read && alive[r.OwnerPID] {
			continue // it exited after ps -A, perhaps with its pane: the next check tells
		}
		if !alive[r.OwnerPID] || (r.OwnerStarted != "" && !sameStart(r.OwnerStarted, now)) {
			logErr("clearing the resume of "+r.PaneID, status.ClearResume(st, r.PaneID))
		}
	}
}

// keepRestore is the status check's part in restore: it saves snapshots
// and forgets the resume commands of agents that exited.
func keepRestore(st *store.Store) {
	procs := processes()
	captureSnapshots(st, procs)
	panes, err := tmux.ListPanes()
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
// panes come, go or are renamed.
func RunSnapshot(args []string) {
	st, err := quietStore()
	if err != nil {
		return
	}
	defer st.Close()
	captureSnapshots(st, processes())
}

// recordClaude records `claude --resume <id>` for the pane on SessionStart.
// Subagents and -p runs aren't recorded.
func recordClaude(st *store.Store, target string, in claude.Input) {
	if in.AgentType != "" || in.SessionID == "" {
		return
	}
	p, err := registerPane(st, target)
	if err != nil || p.WsPane == "" {
		return
	}
	// ps gives a command line, not argv: an argument with a space in it
	// comes back split.
	owner, args := restore.AgentArgs(os.Getppid(), p.PID, processes())
	if owner == 0 {
		return
	}
	cmd, ok := restore.ClaudeResume(args, in.SessionID)
	if !ok {
		return
	}
	cwd := in.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	logErr("recording the resume command", status.SetResume(st, p.WsPane, status.Resume{
		Command: cmd, Cwd: cwd, OwnerPID: owner, OwnerStarted: startTimes([]int{owner})[owner],
	}))
}

// setResume is `wisp pane set-resume [--pid <owner>] [--cwd <dir>] -- <command…>`
// and `wisp pane set-resume --clear`, for agents to record their own resume
// command.
func setResume(target string, args []string) {
	usage := func() {
		fmt.Fprintln(os.Stderr, "usage: wisp pane set-resume [--pid <owner>] [--cwd <dir>] -- <command…>\n       wisp pane set-resume --clear")
		os.Exit(1)
	}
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
				usage()
			}
			if args[i] == "--pid" {
				n, err := strconv.Atoi(args[i+1])
				if err != nil {
					usage()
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
			usage()
		}
	}
	if target == "" {
		// No --pane here: without --pid the owner is found from the
		// processes above this one, so set-resume runs inside the agent's pane.
		fatal("not in a tmux pane (no $TMUX_PANE); run set-resume from the agent's pane")
	}
	if !clear && len(cmd) == 0 {
		usage()
	}
	st, err := quietStore()
	if err != nil {
		fatal("%v", err)
	}
	defer st.Close()
	p, err := registerPane(st, target)
	if err != nil {
		fatal("%v", err)
	}
	if p.WsPane == "" {
		return // not a wisp session
	}
	if clear {
		if err := status.DeclineResume(st, p.WsPane); err != nil {
			fatal("%v", err)
		}
		return
	}
	if owner == 0 {
		owner, _ = restore.AgentArgs(os.Getppid(), p.PID, processes()) // the agent that ran this command
	}
	if err := status.SetResume(st, p.WsPane, status.Resume{
		Command: cmd, Cwd: cwd, OwnerPID: owner, OwnerStarted: startTimes([]int{owner})[owner],
	}); err != nil {
		fatal("%v", err)
	}
}

// agentStart is an agent to start once its session is built.
type agentStart struct {
	tmuxPane string
	paneID   string
	plan     restore.Plan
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
func loadRecords(st *store.Store, sessionIDs []string) map[string]*restore.Record {
	recs := map[string]*restore.Record{}
	var list []*restore.Record
	for _, sid := range sessionIDs {
		rs, _ := status.SessionResumes(st, sid)
		for _, r := range rs {
			a, _ := status.GetAgent(st, r.PaneID)
			rec := &restore.Record{PaneID: r.PaneID, SessionID: a.SessionID, Command: r.Command, Cwd: r.Cwd,
				Tried: r.RestoreState != ""}
			if a.TranscriptPath != "" {
				if _, err := os.Stat(a.TranscriptPath); err != nil {
					rec.TranscriptGone = true
				}
			}
			rec.Active = status.LastUsed(st, r.PaneID)
			recs[r.PaneID] = rec
			list = append(list, rec)
		}
	}
	// Agents running now keep their conversations.
	live, _ := tmux.ListPanes()
	running, _ := status.Recorded(st)
	for _, r := range running {
		if recs[r.PaneID] != nil || !isLive(r, live) {
			continue
		}
		if a, _ := status.GetAgent(st, r.PaneID); a.SessionID != "" {
			list = append(list, &restore.Record{PaneID: r.PaneID, SessionID: a.SessionID, Live: true})
		}
	}
	restore.Dedupe(list)
	return recs
}

// isLive reports whether a recorded pane is one of tmux's panes now: the
// same %N, carrying the same @ws_pane (a new tmux server reuses %N).
func isLive(r status.Resume, panes []tmux.Pane) bool {
	for _, p := range panes {
		if p.ID == r.TmuxPane && p.WsPane == r.PaneID {
			return true
		}
	}
	return false
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// rebuild creates a session from its snapshot: its windows, splits and
// layouts, each pane tagged with its old @ws_pane, [[windows]] commands
// run, other commands typed but not run. Agents are returned to start.
func rebuild(st *store.Store, cfg *config.Config, members []*task.Worktree, snap restore.Snapshot, recs map[string]*restore.Record, hasSetup func(*task.Worktree) bool) (starts []agentStart, retErr error) {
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
		if err := tmux.SetSessionOption(name, "@ws_session", w.TaskID); err != nil {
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
		plans := make([]restore.Plan, len(win.Panes))
		for i, p := range win.Panes {
			plans[i] = restore.PlanPane(base, p, recs[p.ID], root, cfgWindows, cfg.Restore.Allow, exists)
		}
		var out string
		var err error
		if wi == 0 {
			args := []string{"new-session", "-d", "-P", "-F", "#{window_id}\t#{pane_id}", "-s", name, "-n", win.Name, "-c", plans[0].Dir}
			args = append(args, tmux.EnvArgs(sessionEnv(members))...)
			if wd, ht := restore.LayoutSize(win.Layout); wd > 0 && ht > 0 {
				args = append(args, "-x", strconv.Itoa(wd), "-y", strconv.Itoa(ht))
			}
			out, err = tmux.Output(args...)
			if err == nil {
				_, firstPane, _ := strings.Cut(out, "\t")
				err = keepAgentOut(name, firstPane, plans[0].Dir)
			}
		} else {
			out, err = tmux.Output("new-window", "-d", "-P", "-F", "#{window_id}\t#{pane_id}", "-t", tmux.SessionTarget(name), "-n", win.Name, "-c", plans[0].Dir)
		}
		if err != nil {
			return starts, fmt.Errorf("creating %s:%s: %v", name, win.Name, err)
		}
		windowID, firstPane, _ := strings.Cut(out, "\t")
		tmuxPanes := []string{firstPane}
		for _, plan := range plans[1:] {
			id, err := tmux.Output("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", windowID, "-c", plan.Dir)
			if err != nil {
				return starts, fmt.Errorf("splitting %s:%s: %v", name, win.Name, err)
			}
			tmuxPanes = append(tmuxPanes, id)
		}
		if len(tmuxPanes) > 1 {
			_ = tmux.Run("select-layout", "-t", windowID, win.Layout) // cosmetic: panes keep their default layout
		}
		activePane := ""
		for i, p := range win.Panes {
			tp := tmuxPanes[i]
			plan := plans[i]
			// The old agent is gone: mark the record before the pane is live
			// again, so the 5-second check doesn't clear it as exited.
			switch plan.Kind {
			case restore.Resume:
				if err := status.MarkRestore(st, p.ID, status.RestoreTried); err != nil {
					return starts, fmt.Errorf("marking %s restored: %v", p.ID, err)
				}
			case restore.Fresh:
				if err := status.ClearResume(st, p.ID); err != nil {
					return starts, fmt.Errorf("clearing the resume of %s: %v", p.ID, err)
				}
			}
			if err := tmux.SetPaneOption(tp, "@ws_pane", p.ID); err != nil {
				return starts, fmt.Errorf("tagging pane %s: %v", tp, err)
			}
			if err := status.Register(st, status.Pane{ID: p.ID, SessionID: w.TaskID, TmuxPane: tp, Window: windowID}); err != nil {
				return starts, fmt.Errorf("registering %s: %v", p.ID, err)
			}
			switch plan.Kind {
			case restore.Run:
				cmd := plan.Command
				if owner != nil && hasSetup(owner) && waits[base] {
					cmd = shellQuote(exe()) + " setup --wait " + shellQuote(owner.Address()) + " && " + cmd
				}
				commands = append(commands, paneCommand{pane: tp, text: cmd, run: true})
			case restore.Type:
				commands = append(commands, paneCommand{pane: tp, text: plan.Command})
			case restore.Resume, restore.Fresh:
				s := agentStart{tmuxPane: tp, paneID: p.ID, plan: plan}
				if rec := recs[p.ID]; rec != nil {
					s.fresh = restore.Join(restore.WithoutResume(rec.Command))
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
			_ = tmux.Run("select-pane", "-t", activePane) // cosmetic: focus
		}
		if win.Active {
			activeWindow = windowID
		}
	}
	if activeWindow != "" {
		_ = tmux.Run("select-window", "-t", activeWindow) // cosmetic: focus
	}
	return starts, nil
}

// startAgents starts agents agentBatch at a time. Each resumed one (marked
// tried by rebuild) is watched: if it exits within a few seconds, the pane gets
// a fresh agent and the record is marked failed, so a crash never loops.
func startAgents(st *store.Store, starts []agentStart, sum *summary) {
	for i, s := range starts {
		if i > 0 && i%agentBatch == 0 {
			time.Sleep(2 * time.Second)
		}
		if err := runIn(s.tmuxPane, s.plan.Command); err != nil {
			sum.problems = append(sum.problems, fmt.Sprintf("starting the agent in %s: %v", s.tmuxPane, err))
			continue
		}
		if s.plan.Kind == restore.Resume {
			sum.resumed++
			cmd := exec.Command(exe(), "_watch-agent", s.paneID, s.tmuxPane, s.fresh)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if cmd.Start() == nil {
				_ = cmd.Process.Release() // only errors if already released; the child runs on
			}
		} else {
			sum.fresh = append(sum.fresh, s.reason)
		}
	}
}

// RunWatchAgent is `wisp _watch-agent <pane id> <%N> <fresh command>`.
func RunWatchAgent(args []string) {
	if len(args) != 3 {
		os.Exit(1)
	}
	foreground := func() (string, error) {
		return tmux.Output("display-message", "-p", "-t", args[1], "#{pane_current_command}")
	}
	if !resumeFailed(foreground, time.Now, time.Sleep) {
		return
	}
	st, err := quietStore()
	if err != nil {
		return
	}
	defer st.Close()
	if r, _ := status.GetResume(st, args[0]); r.RestoreState != status.RestoreTried {
		return // re-recorded since: the resume worked
	}
	logErr("marking the restore failed", status.MarkRestore(st, args[0], status.RestoreFailed))
	if args[2] != "" {
		logErr("starting a fresh agent", runIn(args[1], args[2]))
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
func restorable(st *store.Store) (map[string]restore.Snapshot, map[string][]*task.Worktree, []string) {
	rows, _ := session.All(st)
	current, _ := tmux.Output("display-message", "-p", "#{start_time}")
	lastDead := session.LastDeadServer(rows, current)
	all, _ := task.List(st)
	bySession := map[string]*task.Worktree{}
	for _, w := range all {
		if !w.Archived {
			bySession[w.TaskID] = w
		}
	}
	snaps := map[string]restore.Snapshot{}
	ws := map[string][]*task.Worktree{}
	var skipped []string
	for _, r := range rows {
		w := bySession[r.ID]
		if r.Snapshot == nil || r.Stopped || r.Snapshot.Server != lastDead || w == nil {
			continue
		}
		if tmux.SessionExists(r.Name) || tmux.SessionWithID(r.ID) != "" {
			continue // running, perhaps under a name you gave it in tmux
		}
		members, _ := task.Members(st, r.ID)
		if gone := goneWorktrees(members); gone != "" {
			skipped = append(skipped, w.SessionName()+": worktree gone ("+gone+")")
			continue
		}
		snaps[r.ID] = *r.Snapshot
		ws[r.ID] = members
	}
	return snaps, ws, skipped
}

// resumeAll is `wisp resume --all`: it rebuilds the sessions running when
// tmux died, most recently active first, starts their agents a few at a
// time, switches to the latest and prints a summary.
func resumeAll(noAttach bool) {
	st := openStore()
	defer st.Close()
	cfg := loadConfig()
	snaps, ws, skipped := restorable(st)
	// Records from the old layout come back once wisp migrate moves them.
	var old []string
	for sid, members := range ws {
		if err := refuseOldLayout(cfg, target{Task: &task.Task{Name: members[0].SessionName()}, Members: members}); err != nil {
			old = append(old, err.Error())
			delete(snaps, sid)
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
		return
	}
	order := restore.Order(snaps)
	recs := loadRecords(st, order)
	var starts []agentStart
	for _, sid := range order {
		members := ws[sid]
		snap := snaps[sid]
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
		return
	}
	first := firstRestored(order, ws)
	if first == "" {
		return
	}
	if err := tmux.AttachOrSwitch(first); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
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
// lays out a task. It runs each worktree's session hooks around it, tags it
// and reruns failed setup. Agents are returned, not started.
func buildSession(st *store.Store, cfg *config.Config, members []*task.Worktree, snap *restore.Snapshot, recs map[string]*restore.Record) ([]agentStart, error) {
	w := members[0]
	for _, m := range members {
		if err := runHooks("before-session-create", cfg, cfg.RepoHooks(m.Repo), m.Path, setupEnv(cfg, m)); err != nil {
			return nil, err
		}
	}
	runs := map[*task.Worktree]int64{}
	for _, m := range members {
		if setup.NeedsRerun(st, m.ID) {
			runs[m] = beginSetup(st, cfg, m)
		}
	}
	hasSetup := func(m *task.Worktree) bool { return len(cfg.SetupFor(m.Repo)) > 0 }
	var starts []agentStart
	var err error
	if snap != nil && len(snap.Windows) > 0 {
		starts, err = rebuild(st, cfg, members, *snap, recs, hasSetup)
	} else {
		err = openWindows(w.SessionName(), w.TaskID, sessionEnv(members), taskWindows(cfg, members, exe(), hasSetup))
	}
	if err != nil {
		return starts, err
	}
	if err := tmux.SetSessionOption(w.SessionName(), "@ws_session", w.TaskID); err != nil {
		return starts, err
	}
	for m, id := range runs {
		if id != 0 {
			if err := openSetupWindow(m, id); err != nil {
				return starts, err
			}
		}
	}
	for _, m := range members {
		if err := runHooks("after-session-create", cfg, cfg.RepoHooks(m.Repo), m.Path, setupEnv(cfg, m)); err != nil {
			return starts, err
		}
	}
	return starts, nil
}

func runHooks(event string, cfg *config.Config, repoHooks map[string][]string, dir string, env hook.Env) error {
	global, repo := hook.Resolve(event, cfg.Hooks, repoHooks)
	return hook.Run(global, repo, dir, env)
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
