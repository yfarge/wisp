package command

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wisp/claude"
	"wisp/config"
	"wisp/notify"
	"wisp/restore"
	"wisp/status"
	"wisp/store"
	"wisp/task"
	"wisp/tmux"
)

// notifyDelay is how long a status must hold before it's notified.
const notifyDelay = 2 * time.Second

// settle is how old a status must be before the 5-second check corrects
// it, so a hook and the check racing can't flip it.
const settle = 3 * time.Second

// quietStore opens wisp.db for the commands tmux and Claude run many times a
// minute: no import, no backup, and no output when it fails.
func quietStore() (*store.Store, error) { return store.Open(store.DefaultPath()) }

// RunPane handles `wisp pane <register|status|seen>`, the agent-agnostic
// status commands. Each finds its pane through --pane or $TMUX_PANE.
//
//	wisp pane register [%N]
//	wisp pane status <working|needs_you|done|idle|none> [--reason r] [--agent name] [--pane %N]
//	wisp pane seen [%N]
func RunPane(args []string) {
	usage := func() {
		fmt.Fprintln(os.Stderr, "usage: wisp pane status <working|needs_you|done|idle|none> [--reason r] [--agent name] [--pane %N]\n       wisp pane register [%N]\n       wisp pane seen [%N]\n       wisp pane set-resume [--pid <owner>] [--cwd <dir>] -- <command…>\n       wisp pane set-resume --clear")
		os.Exit(1)
	}
	if len(args) < 1 {
		usage()
	}
	target := os.Getenv("TMUX_PANE")
	switch args[0] {
	case "set-resume":
		setResume(target, args[1:])
	case "register", "seen":
		if len(args) > 2 {
			usage()
		}
		if len(args) == 2 {
			target = args[1]
		}
		if target == "" {
			return
		}
		st, err := quietStore()
		if err != nil {
			return
		}
		defer st.Close()
		if args[0] == "register" {
			_, err := registerPane(st, target)
			logErr("registering pane "+target, err)
		} else {
			markSeen(st, target)
		}
	case "status":
		if len(args) < 2 {
			usage()
		}
		s := status.Status(args[1])
		if s == "none" {
			s = status.None
		}
		switch s {
		case status.None, status.Working, status.NeedsYou, status.Done, status.Idle:
		default:
			usage()
		}
		reason, agent := "", ""
		for i := 2; i < len(args); i++ {
			if i+1 >= len(args) {
				usage()
			}
			switch args[i] {
			case "--reason":
				reason = args[i+1]
			case "--agent":
				agent = args[i+1]
			case "--pane":
				target = args[i+1]
			default:
				usage()
			}
			i++
		}
		if target == "" {
			fatal("not in a tmux pane (no $TMUX_PANE); pass --pane")
		}
		st, err := quietStore()
		if err != nil {
			fatal("%v", err)
		}
		defer st.Close()
		if _, err := report(st, target, status.Change{Status: s, Reason: reason, Agent: agent, Source: status.SourceHook}, true); err != nil {
			fatal("%v", err)
		}
	default:
		usage()
	}
}

// registerPane tags a pane in a wisp session with @ws_pane and records it.
// It returns the pane, with WsPane "" when it isn't in a wisp session.
func registerPane(st *store.Store, target string) (tmux.Pane, error) {
	p, err := tmux.PaneInfo(target)
	if err != nil || p.WsSession == "" {
		return p, err
	}
	if p.WsPane == "" {
		// tmux hooks and wisp itself may register a new pane at once: the
		// first id set is the pane's.
		id, err := tmux.ClaimPaneOption(p.ID, "@ws_pane", store.NewID())
		if err != nil {
			return p, err
		}
		p.WsPane = id
	}
	return p, status.Register(st, status.Pane{ID: p.WsPane, SessionID: p.WsSession, TmuxPane: p.ID, Window: p.Window})
}

// tagPanes registers every pane of a session wisp just built.
func tagPanes(st *store.Store, session string) {
	panes, err := tmux.ListPanes()
	if err != nil {
		return
	}
	for _, p := range panes {
		if p.Session == session {
			_, err := registerPane(st, p.ID)
			logErr("registering pane "+p.ID, err)
		}
	}
}

// report applies a status change to the pane target, updates the window's
// icon, and, when asked, notifies after notifyDelay. Panes outside wisp
// sessions are left alone.
func report(st *store.Store, target string, c status.Change, notifyChange bool) (bool, error) {
	p, err := registerPane(st, target)
	if err != nil || p.WsPane == "" {
		return false, err
	}
	c.PaneID, c.SessionID, c.TmuxPane, c.Window = p.WsPane, p.WsSession, p.ID, p.Window
	if c.Status == status.Done && p.Looking {
		c.Status = status.Idle // you watched it finish
	}
	changed, err := status.Set(st, c)
	if err != nil || !changed {
		return changed, err
	}
	logErr("touching task "+p.WsSession, task.Touch(st, p.WsSession, time.Now()))
	refreshIcon(st, p.Window)
	if notifyChange && (c.Status == status.NeedsYou || c.Status == status.Done) {
		if cur, err := status.Get(st, p.WsPane); err == nil && cur != nil {
			spawnNotify(p.WsPane, cur.StatusSince)
		}
	}
	return true, nil
}

func refreshIcon(st *store.Store, window string) {
	if window == "" {
		return
	}
	if icon, err := status.WindowIcon(st, window); err == nil {
		_ = tmux.SetWindowOption(window, "@ws_icon", icon) // cosmetic: the next check redraws it
	}
}

// markSeen marks a done pane idle once you look at it. The hooks that
// call it also fire when the picker passes through a session on its way
// elsewhere; by the time this runs, you aren't looking at that one.
func markSeen(st *store.Store, target string) {
	p, err := tmux.PaneInfo(target)
	if err != nil || p.WsPane == "" || !p.Looking {
		return
	}
	logErr("touching task "+p.WsSession, task.Touch(st, p.WsSession, time.Now())) // a focus is activity
	if changed, _ := status.Seen(st, p.WsPane); changed {
		refreshIcon(st, p.Window)
	}
}

// RunHook handles `wisp hook claude <event>`, which Claude Code's hooks
// call with the event's JSON on stdin. It never fails the hook: a status
// problem must not get in the agent's way.
func RunHook(args []string) {
	if len(args) != 2 || args[0] != "claude" {
		fmt.Fprintln(os.Stderr, "usage: wisp hook claude <event>")
		os.Exit(1)
	}
	event := args[1]
	in, _ := claude.ParseInput(os.Stdin)
	target := os.Getenv("TMUX_PANE")
	if target == "" {
		return
	}
	act := claude.Map(event, in)
	resume := event == "SessionStart" || event == "CwdChanged"
	if act.Kind == claude.Ignore && !resume {
		return
	}
	// A `claude -p` run in the pane, started by its agent or a script, has
	// the pane's $TMUX_PANE, so its hooks come here too. It isn't the pane's
	// agent: its status and conversation aren't the pane's.
	if restore.UnderPrintRun(os.Getppid(), processes()) {
		return
	}
	st, err := quietStore()
	if err != nil {
		return
	}
	defer st.Close()

	// Resume records come first: a compaction's SessionStart changes no
	// status but may change the conversation.
	switch event {
	case "SessionStart":
		recordClaude(st, target, in)
	case "CwdChanged":
		if p, err := tmux.PaneInfo(target); err == nil && p.WsPane != "" {
			cwd := in.NewCwd
			if cwd == "" {
				cwd = in.Cwd
			}
			logErr("recording the working folder", status.SetResumeCwd(st, p.WsPane, cwd))
		}
	}
	if act.Kind == claude.Ignore {
		return
	}

	c := status.Change{Status: act.Status, Reason: act.Reason, Agent: "claude", Source: status.SourceHook}
	if act.Kind == claude.Clear {
		c.Status, c.Reason = status.None, ""
	}
	if _, err := report(st, target, c, true); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: %v\n", err)
		return
	}

	if event == "SessionStart" || act.Kind == claude.Stop {
		p, err := tmux.PaneInfo(target)
		if err != nil || p.WsPane == "" {
			return
		}
		info := status.AgentInfo{SessionID: in.SessionID, TranscriptPath: in.TranscriptPath}
		// At SessionStart too: a resumed conversation has its title already.
		if in.TranscriptPath != "" {
			t := claude.ReadTranscript(in.TranscriptPath)
			info.Title, info.Recap, info.RecapAt = t.Title, t.Recap, t.RecapAt
			info.LastPrompt, info.LastReply = t.LastPrompt, t.LastReply
		}
		switch {
		case event == "SessionStart":
			logErr("recording the conversation", status.NewConversation(st, p.WsPane, info))
		case in.TranscriptPath != "":
			logErr("saving the transcript", status.SaveTranscript(st, p.WsPane, info))
		default:
			logErr("saving the agent", status.SaveAgent(st, p.WsPane, info))
		}
	}
}

// spawnNotify starts a detached `wisp _notify`, which waits notifyDelay and
// notifies if the status still holds.
func spawnNotify(paneID string, since time.Time) {
	cmd := exec.Command(exe(), "_notify", paneID, store.Stamp(since))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		_ = cmd.Process.Release() // only errors if already released; the child runs on
	}
}

// RunNotify is `wisp _notify <pane> <since>`.
func RunNotify(args []string) {
	if len(args) != 2 {
		os.Exit(1)
	}
	time.Sleep(notifyDelay)
	st, err := quietStore()
	if err != nil {
		return
	}
	defer st.Close()
	p, err := status.Get(st, args[0])
	if err != nil || p == nil || store.Stamp(p.StatusSince) != args[1] || p.TmuxPane == "" {
		return // it changed since, or it's gone
	}
	if p.Status != status.NeedsYou && p.Status != status.Done {
		return
	}
	info, err := tmux.PaneInfo(p.TmuxPane)
	if err != nil || info.Looking {
		return
	}
	logErr("notifying", notify.FromEnv().Notify(noteFor(st, p, info.Session)))
}

// noteFor is pane p's notification: its session's name, then what happened
// and in which conversation (which tells a task's agents apart), then the
// task's outcome line. macOS cuts a subtitle at about 33 characters but
// wraps the body, so with an outcome line what happened is the subtitle,
// led by "done" or "needs you", and the outcome the body.
func noteFor(st *store.Store, p *status.Pane, session string) notify.Note {
	msg := status.Describe(p.Status, p.Reason)
	if a, err := status.GetAgent(st, p.ID); err == nil && a.Title != "" {
		msg += " · " + a.Title
	}
	n := notify.Note{Title: session, Message: msg, Pane: p.TmuxPane, Mood: noteMood(p.Status, p.Reason)}
	if t, err := task.GetTask(st, p.SessionID); err == nil && t.About != "" {
		n.Subtitle, n.Message = msg, t.About
	}
	return n
}

// noteMood picks Wisp's face for a notification.
func noteMood(s status.Status, reason string) string {
	switch {
	case s == status.Done:
		return notify.MoodDone
	case strings.HasPrefix(reason, status.ReasonFailed) || reason == status.ReasonSetupFailed: // "failed: rate_limit"
		return notify.MoodFailed
	}
	return notify.MoodNeedsYou
}

// RunStatusLine is `wisp status-line`, which tmux runs on every status-bar
// redraw (every 5 s). It checks the statuses against Claude's own view,
// then prints the sessions waiting on you.
func RunStatusLine(args []string) {
	st, err := quietStore()
	if err != nil {
		return
	}
	defer st.Close()
	check(st, time.Now())
	keepRestore(st)
	q, err := status.Queue(st)
	if err != nil {
		return
	}
	fmt.Print(queueLine(q))
}

// queueLine renders the queue for the status bar, at most five sessions.
func queueLine(q []status.Entry) string {
	if len(q) == 0 {
		return ""
	}
	var parts []string
	for i, e := range q {
		if i == 5 {
			parts = append(parts, fmt.Sprintf("#[dim]+%d#[default]", len(q)-5))
			break
		}
		icon := status.Icon(e.Status, e.Reason)
		if e.Count > 1 {
			icon += fmt.Sprintf("#[fg=colour245]%d#[default]", e.Count)
		}
		parts = append(parts, icon+" "+e.Session)
	}
	return strings.Join(parts, "  ") + "  "
}

// check corrects pane statuses: panes that are gone lose their status, and
// each Claude's status is checked against `claude agents --json`.
func check(st *store.Store, now time.Time) {
	panes, err := tmux.ListPanes()
	if err != nil {
		return
	}
	live := map[string]tmux.Pane{}
	for _, p := range panes {
		live[p.ID] = p
	}

	agents, agentsOK := claudeAgents()
	byPane := map[string]claude.Agent{}
	if agentsOK && len(agents) > 0 {
		parents := processParents()
		panePids := map[int]string{}
		for _, p := range panes {
			if p.WsSession != "" {
				panePids[p.PID] = p.ID
			}
		}
		for _, a := range agents {
			if id := claude.PaneOf(a.PID, parents, panePids); id != "" {
				byPane[id] = a
			}
		}
	}

	// A correction into needs you notifies, as a hook's report does: some
	// waits only the check sees (a sandbox request). Not for the first
	// status wisp sees of an agent, which may be long-standing, and not into
	// done: the check's done is an Esc you pressed; a turn that ends on its
	// own reports done through the Stop hook.
	// from is the status the correction was decided from: a hook that
	// wrote since wins.
	set := func(p tmux.Pane, from status.Expect, s status.Status, reason string) {
		if s == status.Done && p.Active && tmux.FocusedSessions()[p.Session] {
			s = status.Idle
		}
		notify := from.Status != status.None && s == status.NeedsYou
		_, err := report(st, p.ID, status.Change{Status: s, Reason: reason, Agent: "claude", Source: status.SourceCheck, Expect: &from}, notify)
		logErr("correcting pane "+p.ID, err)
	}

	// Panes that are gone lose their %N, which tmux hands out again after
	// a restart, with or without a status: `wisp explain %N` must find the
	// pane there now.
	placed, _ := status.Placed(st)
	for _, row := range placed {
		if lp, ok := live[row.TmuxPane]; !ok || lp.WsPane != row.ID {
			logErr("detaching pane "+row.ID, status.Detach(st, row.ID, status.SourceCheck))
			refreshIcon(st, row.Window)
		}
	}

	known, _ := status.Live(st)
	seen := map[string]bool{}
	for _, row := range known {
		lp, ok := live[row.TmuxPane]
		if !ok || lp.WsPane != row.ID {
			logErr("detaching pane "+row.ID, status.Detach(st, row.ID, status.SourceCheck))
			refreshIcon(st, row.Window)
			continue
		}
		seen[lp.ID] = true
		if lp.Window != row.Window {
			// Moved to another window (break-pane, join-pane), which fires no
			// hook wisp listens to: its icon goes along.
			logErr("moving pane "+row.ID, status.Register(st, status.Pane{ID: row.ID, SessionID: row.SessionID, TmuxPane: lp.ID, Window: lp.Window}))
			refreshIcon(st, row.Window)
			refreshIcon(st, lp.Window)
		}
		if row.Agent != "claude" || !agentsOK || now.Sub(row.StatusSince) < settle {
			continue
		}
		read := status.Expect{Status: row.Status, Since: row.StatusSince}
		a, ok := byPane[lp.ID]
		if !ok { // Claude exited without SessionEnd
			_, err := report(st, lp.ID, status.Change{Status: status.None, Source: status.SourceCheck, Expect: &read}, false)
			logErr("clearing pane "+lp.ID, err)
			continue
		}
		if s, reason, change := claude.Correct(row.Status, row.Reason, a); change {
			set(lp, read, s, reason)
		}
	}
	// Claudes wisp has no status for, like ones started before the hooks.
	for id, a := range byPane {
		if !seen[id] {
			if s, reason, change := claude.Correct(status.None, "", a); change {
				set(live[id], status.Expect{Status: status.None}, s, reason)
			}
		}
	}
	// Agents wisp hasn't heard from: their conversation and resume command.
	if len(byPane) > 0 {
		var procs map[int]restore.Proc
		procOf := func(pid int) ([]string, string) {
			if procs == nil {
				procs = map[int]restore.Proc{}
				for _, p := range processes() {
					procs[p.PID] = p
				}
			}
			p, ok := procs[pid]
			if !ok {
				return nil, ""
			}
			return strings.Fields(p.Args), startTimes([]int{pid})[pid]
		}
		projects := claudeProjectsDir()
		for id, a := range byPane {
			if lp := live[id]; lp.WsPane != "" {
				learnAgent(st, lp.WsPane, a, projects, procOf)
			}
		}
	}
	logErr("pruning events", status.PruneEvents(st, now))
}

// claudeProjectsDir is where Claude Code keeps conversations.
func claudeProjectsDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "projects")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "projects")
}

func claudeAgents() ([]claude.Agent, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "claude", "agents", "--json").Output()
	if err != nil {
		return nil, false
	}
	agents, err := claude.ParseAgents(out)
	return agents, err == nil
}

func processParents() map[int]int {
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=").Output()
	m := map[int]int{}
	if err != nil {
		return m
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 {
			pid, _ := strconv.Atoi(f[0])
			ppid, _ := strconv.Atoi(f[1])
			m[pid] = ppid
		}
	}
	return m
}

// RunJump is `wisp jump` (prefix + N): switch to the pane waiting longest.
func RunJump(args []string) {
	st, err := quietStore()
	if err != nil {
		fatal("%v", err)
	}
	defer st.Close()
	q, err := status.Queue(st)
	if err != nil {
		fatal("%v", err)
	}
	if len(q) == 0 {
		_ = tmux.Run("display-message", "wisp: nothing is waiting on you") // cosmetic
		return
	}
	if err := goToPane(q[0].TmuxPane); err != nil {
		fatal("%v", err)
	}
}

// RunExplain is `wisp explain <task | %N | pane id>`: a pane's recent status
// events and where they came from, for a status that looks wrong.
func RunExplain(args []string) {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: wisp explain <task | %N | pane id>")
		os.Exit(1)
	}
	st := openStore()
	defer st.Close()

	var panes []*status.Pane
	arg := args[0]
	switch {
	case strings.HasPrefix(arg, "%"):
		if p, _ := status.ByTmuxPane(st, arg); p != nil {
			panes = append(panes, p)
		}
	default:
		if p, _ := status.Get(st, arg); p != nil {
			panes = append(panes, p)
		} else {
			t := mustTarget(st, loadConfig(), arg)
			panes, _ = status.SessionPanes(st, t.Task.ID)
		}
	}
	if len(panes) == 0 {
		fatal("no panes recorded for %s", arg)
	}
	for _, p := range panes {
		where := p.TmuxPane
		if where == "" {
			where = "gone"
		}
		agent := p.Agent
		if agent == "" {
			agent = "no agent"
		}
		fmt.Printf("pane %s (%s, window %s, %s): %s", p.ID, where, p.Window, agent, status.Describe(p.Status, p.Reason))
		if !p.StatusSince.IsZero() {
			fmt.Printf(" since %s", p.StatusSince.Local().Format("Jan 2 15:04:05"))
		}
		fmt.Println()
		events, _ := status.Events(st, p.ID, 15)
		for _, e := range events {
			fmt.Printf("  %s  %-6s %s → %s\n", e.At.Local().Format("Jan 2 15:04:05"), e.Source,
				status.Describe(e.From, ""), status.Describe(e.To, e.Reason))
		}
	}
}

// RunTmuxInit is `wisp tmux-init`, run from tmux.conf with
// `run-shell "wisp tmux-init"`. It sets up what status needs: pane ids for
// windows and splits you add, focus tracking, the 5-second redraw, the
// window icons, the queue on the right of the status bar, prefix + N, and
// prefix + s for the picker.
// It's safe to run again.
func RunTmuxInit(args []string) {
	if cfg, err := config.Load(); err == nil {
		startPurge(cfg) // finishes deletions a remove left unfinished
	}
	ws := shellQuote(exe())
	cmds := [][]string{
		{"set-option", "-g", "focus-events", "on"},
		{"set-option", "-g", "status-interval", "5"},
		{"set-hook", "-g", "after-new-window[90]", `run-shell -b "` + ws + ` pane register #{pane_id}"`},
		{"set-hook", "-g", "after-split-window[90]", `run-shell -b "` + ws + ` pane register #{pane_id}"`},
		{"set-hook", "-g", "pane-focus-in[90]", `run-shell -b "` + ws + ` pane seen #{pane_id}"`},
		{"set-hook", "-g", "client-session-changed[90]", `run-shell -b "` + ws + ` pane seen #{pane_id}"`},
		{"set-hook", "-g", "session-window-changed[90]", `run-shell -b "` + ws + ` pane seen #{pane_id}"`},
		{"bind-key", "N", "run-shell", "-b", ws + " jump"},
	}
	// Snapshots are saved at once when windows and panes come, go or are
	// renamed; the 5-second check catches the rest.
	for _, h := range []string{"after-new-window", "after-split-window", "after-kill-pane", "pane-exited", "window-renamed", "window-unlinked", "after-select-layout"} {
		cmds = append(cmds, []string{"set-hook", "-g", h + "[91]", `run-shell -b "` + ws + ` snapshot"`})
	}
	for _, c := range cmds {
		if err := tmux.Run(c...); err != nil {
			fatal("%v", err)
		}
	}
	const icon = "#{?@ws_icon,#{@ws_icon} ,}"
	for _, opt := range []string{"window-status-format", "window-status-current-format"} {
		cur, _ := tmux.Output("show-options", "-gv", opt)
		if !strings.Contains(cur, "@ws_icon") {
			if err := tmux.Run("set-option", "-g", opt, icon+cur); err != nil {
				fatal("%v", err)
			}
		}
	}
	right, _ := tmux.Output("show-options", "-gv", "status-right")
	if !strings.Contains(right, "status-line") {
		if err := tmux.Run("set-option", "-g", "status-right", "#("+ws+" status-line)"+right); err != nil {
			fatal("%v", err)
		}
	}
	if n, _ := tmux.Output("show-options", "-gv", "status-right-length"); atoi(n) < 120 {
		if err := tmux.Run("set-option", "-g", "status-right-length", "120"); err != nil {
			fatal("%v", err)
		}
	}
	replaceForeignPicker()
	removeOldPicker()
	if err := tmux.Source(pickBinding(ws)); err != nil {
		fatal("%v", err)
	}
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

// learnAgent catches wisp up on a Claude it has heard nothing from, such as
// one started before the hooks: it reads the conversation, for the
// picker, and records how to resume it. An agent whose conversation wisp
// knows is left to its hooks. proc gives a process's command line and
// start time.
func learnAgent(st *store.Store, paneID string, a claude.Agent, projectsDir string, proc func(pid int) ([]string, string)) {
	if a.SessionID == "" {
		return
	}
	known, err := status.GetAgent(st, paneID)
	if err != nil {
		return
	}
	if known.SessionID == a.SessionID {
		// No record yet, unless the agent cleared its own: that stays.
		if !status.HasResume(st, paneID) && !status.ResumeDeclined(st, paneID) {
			recordRunning(st, paneID, a, proc)
		}
		return
	}
	info := status.AgentInfo{SessionID: a.SessionID}
	if path := claude.FindTranscript(projectsDir, a.SessionID, a.Cwd); path != "" {
		t := claude.ReadTranscript(path)
		info.TranscriptPath = path
		info.Title, info.Recap, info.RecapAt = t.Title, t.Recap, t.RecapAt
		info.LastPrompt, info.LastReply = t.LastPrompt, t.LastReply
	}
	logErr("recording the conversation", status.NewConversation(st, paneID, info))
	recordRunning(st, paneID, a, proc)
}

// recordRunning records a running Claude's resume command from its
// process's command line.
func recordRunning(st *store.Store, paneID string, a claude.Agent, proc func(pid int) ([]string, string)) {
	args, started := proc(a.PID)
	if cmd, ok := restore.ClaudeResume(args, a.SessionID); ok && len(args) > 0 {
		logErr("recording the resume command", status.SetResume(st, paneID, status.Resume{Command: cmd, Cwd: a.Cwd, OwnerPID: a.PID, OwnerStarted: started}))
	}
}
