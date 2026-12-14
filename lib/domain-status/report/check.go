package report

import (
	"errors"
	"strings"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Settle is how old a status must be before the check corrects it, so a
// hook and the check racing can't flip it.
const Settle = 3 * time.Second

// Check is one pass of the status check, which wispd runs every 5 s: what
// it read of tmux, Claude and the processes, and what it writes with.
type Check struct {
	// Panes are the live panes of wispd's tmux server, their tags as qids
	// (LivePanes).
	Panes []tmux.Pane
	// Agents are the Claudes `claude agents --json` listed, AgentsOK
	// whether it could, and ReadAt when it was asked: what the check
	// learns from it is as of then, so a hook that ran after it isn't
	// taken for an older one.
	Agents   []claude.Agent
	AgentsOK bool
	ReadAt   time.Time
	// Procs is the process table, which finds each Claude's pane and
	// command line; StartTimes reads when processes started.
	Procs      []snapshot.Proc
	StartTimes func(pids []int) map[int]string
	// Focused gives the sessions a client is looking at.
	Focused func() map[string]bool
	// ProjectsDir is where Claude Code keeps conversations.
	ProjectsDir string
	// Tag tags an untagged pane of a wisp session before the check
	// corrects it, as a hook's report does; nil leaves it untagged.
	Tag     Claim
	SetIcon SetIcon
	Logf    Logf
}

// ErrMissedClaude is why the check can't use a listing: `claude agents`
// listed no Claude, yet the process table shows one under a wisp pane.
var ErrMissedClaude = errors.New("claude agents listed no Claude while one runs in a wisp pane: the check clears no pane until it lists them")

// MissedClaude is ErrMissedClaude when `claude agents` answered an empty
// list (AgentsOK, no Agents) while Procs shows a claude process under a
// pane of a wisp session, else nil. Such a list can't be told from every
// Claude quitting at once (wispd may run with another config folder, or
// without a terminal), so the check doesn't use it: it clears no pane and
// ends no agent that pass.
func (c Check) MissedClaude() error {
	if !c.AgentsOK || len(c.Agents) > 0 {
		return nil
	}
	parents, panePids := snapshot.Parents(c.Procs), c.panePids()
	for _, p := range c.Procs {
		if claudeh.IsClaude(strings.Fields(p.Args)) && pane.Of(p.PID, parents, panePids) != "" {
			return ErrMissedClaude
		}
	}
	return nil
}

// panePids are the tmux panes of wisp's sessions by their shell's pid.
func (c Check) panePids() map[int]string {
	out := map[int]string{}
	for _, p := range c.Panes {
		if p.WsSession != "" {
			out[p.PID] = p.ID
		}
	}
	return out
}

// Run corrects pane statuses as of now: panes that are gone lose their
// status and their agent, panes that moved window take their icon along,
// and each Claude's status is checked against Claude's own view (Agents),
// unless that view is unusable (MissedClaude). A Claude wisp has heard
// nothing from gets an agent, its conversation and its resume command
// (LearnAgent). It leaves old status events to wispd's history chore.
func (c Check) Run(st *sqlite.Store, now time.Time) {
	live := map[string]tmux.Pane{}
	for _, p := range c.Panes {
		live[p.ID] = p
	}
	agentsOK := c.AgentsOK && c.MissedClaude() == nil
	byPane := map[string]claude.Agent{}
	if agentsOK && len(c.Agents) > 0 {
		parents, panePids := snapshot.Parents(c.Procs), c.panePids()
		for _, a := range c.Agents {
			if id := pane.Of(a.PID, parents, panePids); id != "" {
				byPane[id] = a
			}
		}
	}
	icon := func(window string) { RefreshIcon(st, window, c.SetIcon) }

	// A correction into needs you notifies, as a hook's report does: some
	// waits only the check sees (a sandbox request). Not for the first
	// status wisp sees of an agent, which may be long-standing, and not into
	// done: the check's done is an Esc you pressed; a turn that ends on its
	// own reports done through the Stop hook.
	// from is the status the correction was decided from: a hook that
	// wrote since wins. A pane with no open agent gets one as a resume of
	// the Claude's conversation, as LearnAgent would: Claude may have quit
	// since `claude agents` listed it, and its agent ended.
	// An untagged pane of a wisp session is tagged first (Tag), and live
	// takes the tag, for LearnAgent. The change is as of ReadAt: a hook
	// that ran after the listing wins.
	set := func(p tmux.Pane, a claude.Agent, from status.Expect, s status.Status, reason string) {
		if p.WsPane == "" && c.Tag != nil {
			var err error
			if p, err = Tag(p, c.Tag); err != nil {
				c.Logf.err("tagging pane "+p.ID, err)
				return
			}
			live[p.ID] = p
		}
		if s == status.Done && p.Active && c.focused()[p.Session] {
			s = status.Idle
		}
		notifies := from.Status != status.None && s == status.NeedsYou
		ch, err := Report(st, p, status.Change{Status: s, Reason: reason, Agent: "claude", Source: status.SourceCheck, Expect: &from,
			Notify: notifies, At: c.ReadAt}, agent.SourceCheck, a.SessionID, c.Logf)
		c.Logf.err("correcting pane "+p.ID, err)
		if ch.Changed {
			icon(ch.Window)
		}
	}

	// Panes that are gone lose their %N, which tmux hands out again after
	// a restart, with or without a status: `wisp explain %N` must find the
	// pane there now. Their harness went with them, so their agent ends:
	// restore reopens it, and so does resuming its conversation elsewhere.
	// Only an agent started by now ends, not one started in the pane since
	// tmux was listed.
	detach := func(row *status.Pane) {
		c.Logf.err("detaching pane "+string(row.ID), status.Detach(st, row.ID, status.SourceCheck))
		c.Logf.err("ending the agent of "+string(row.ID), agent.End(st, row.ID, now))
		icon(row.Window)
	}
	placed, _ := status.Placed(st)
	for _, row := range placed {
		if lp, ok := live[row.TmuxPane]; !ok || lp.WsPane != string(row.ID) {
			detach(row)
		}
	}

	known, _ := status.Live(st)
	seen := map[string]bool{}
	for _, row := range known {
		lp, ok := live[row.TmuxPane]
		if !ok || lp.WsPane != string(row.ID) {
			detach(row)
			continue
		}
		seen[lp.ID] = true
		if lp.Window != row.Window {
			// Moved to another window (break-pane, join-pane), which fires no
			// hook wisp listens to: its icon goes along.
			c.Logf.err("moving pane "+string(row.ID), pane.Register(st, pane.Pane{ID: row.ID, SessionID: row.SessionID, TmuxPane: lp.ID, Window: lp.Window}))
			icon(row.Window)
			icon(lp.Window)
		}
		if row.Agent != "claude" || !agentsOK || now.Sub(row.StatusSince) < Settle {
			continue
		}
		read := status.Expect{Status: row.Status, Since: row.StatusSince}
		a, ok := byPane[lp.ID]
		if !ok { // Claude exited without SessionEnd
			// Its pane is still here, so this isn't tmux dying (those panes
			// are detached above): Claude quit, and its agent ends: the one
			// that had the status read, not one started since. A hook that
			// wrote since wins. It quit before `claude agents` was asked, so
			// its agent ends then: a Claude started in the pane after that
			// isn't taken for a late hook of the one that quit.
			ch, err := Report(st, lp, status.Change{Status: status.None, Source: status.SourceCheck, Expect: &read, At: c.ReadAt}, agent.SourceHook, "", c.Logf)
			c.Logf.err("clearing pane "+lp.ID, err)
			if ch.Changed {
				icon(ch.Window)
				c.Logf.err("ending the agent of "+string(row.ID), endAgent(st, row.ID, read.Since, c.ReadAt))
			}
			continue
		}
		if s, reason, change := status.Correct(row.Status, row.Reason, a); change {
			set(lp, a, read, s, reason)
		}
	}
	// Claudes wisp has no status for, like ones started before the hooks.
	for id, a := range byPane {
		if !seen[id] {
			if s, reason, change := status.Correct(status.None, "", a); change {
				set(live[id], a, status.Expect{Status: status.None}, s, reason)
			}
		}
	}
	// Agents wisp hasn't heard from: their conversation and resume command.
	if len(byPane) > 0 {
		var procs map[int]snapshot.Proc
		procOf := func(pid int) ([]string, string) {
			if procs == nil {
				procs = map[int]snapshot.Proc{}
				for _, p := range c.Procs {
					procs[p.PID] = p
				}
			}
			p, ok := procs[pid]
			if !ok {
				return nil, ""
			}
			started := ""
			if c.StartTimes != nil {
				started = c.StartTimes([]int{pid})[pid]
			}
			return strings.Fields(p.Args), started
		}
		for id, a := range byPane {
			if lp := live[id]; lp.WsPane != "" {
				LearnAgent(st, pane.ID(lp.WsPane), qid.Qid(lp.WsSession), a, c.ProjectsDir, c.ReadAt, procOf, c.Logf)
			}
		}
	}
}

// focused is Focused's sessions, none when it is nil.
func (c Check) focused() map[string]bool {
	if c.Focused == nil {
		return nil
	}
	return c.Focused()
}

// LearnAgent catches wisp up on a Claude it has heard nothing from, such as
// one started before the hooks: it gives the pane an agent if it has none,
// reads the conversation, for the picker, and records how to resume it. An
// agent whose conversation wisp knows is left to its hooks. readAt is when
// Claude was listed: a conversation it enters starts then, so a hook that
// ran after the listing, such as a /resume's SessionStart, isn't taken for
// an older one. proc gives a process's command line and start time.
func LearnAgent(st *sqlite.Store, paneID pane.ID, taskID qid.Qid, a claude.Agent, projectsDir string, readAt time.Time, proc func(pid int) ([]string, string), logf Logf) {
	if a.SessionID == "" {
		return
	}
	// In a pane with no open agent, how it started is unknown: as a resume
	// of its conversation, an ended agent's conversation brings that agent
	// back. The start is as of readAt: an agent started in the pane, or
	// ended there, after Claude was listed is newer than what the listing
	// says, and the check learns nothing.
	applies, err := startAt(st, paneID, taskID, a.SessionID, readAt)
	if err != nil {
		logf.err("starting the agent of "+string(paneID), err)
		return
	}
	if !applies {
		return
	}
	known, err := agent.Get(st, paneID)
	if err != nil {
		return
	}
	if known.SessionID == a.SessionID {
		// No record yet, unless the agent cleared its own: that stays.
		if !agent.HasResume(st, paneID) && !agent.ResumeDeclined(st, paneID) {
			recordRunning(st, paneID, a, proc, logf)
		}
		return
	}
	info := agent.Info{SessionID: a.SessionID}
	if path := claude.FindTranscript(projectsDir, a.SessionID, a.Cwd); path != "" {
		t := claude.ReadTranscript(path)
		info.TranscriptPath = path
		info.Title, info.Recap, info.RecapAt = t.Title, t.Recap, t.RecapAt
		info.LastPrompt, info.LastReply = t.LastPrompt, t.LastReply
	}
	logf.err("recording the conversation", conversation.NewIn(st.DB, paneID, info, readAt))
	recordRunning(st, paneID, a, proc, logf)
}

// startAt starts the pane's agent for the check (agent.StartIn, source
// check) as of at, in its own transaction, and reports whether it applies.
func startAt(st *sqlite.Store, paneID pane.ID, taskID qid.Qid, sessionID string, at time.Time) (bool, error) {
	tx, err := st.DB.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	_, applies, err := agent.StartIn(tx, paneID, taskID, "claude", agent.SourceCheck, sessionID, at)
	if err != nil || !applies {
		return false, err
	}
	return true, tx.Commit()
}

// recordRunning records a running Claude's resume command from its
// process's command line.
func recordRunning(st *sqlite.Store, paneID pane.ID, a claude.Agent, proc func(pid int) ([]string, string), logf Logf) {
	args, started := proc(a.PID)
	if cmd, ok := claudeh.ClaudeResume(args, a.SessionID); ok && len(args) > 0 {
		logf.err("recording the resume command", agent.SetResume(st, paneID, agent.Resume{Command: cmd, Cwd: a.Cwd, OwnerPID: a.PID, OwnerStarted: started}))
	}
}

// ClearExitedOwners forgets the resume command of each live pane whose
// agent has exited while tmux runs, so a Claude you quit isn't revived.
// procs is the process table, live the live panes by tmux pane, their
// tags as qids, and startTimes reads when processes started.
func ClearExitedOwners(st *sqlite.Store, procs []snapshot.Proc, live map[string]tmux.Pane, startTimes func(pids []int) map[int]string, logf Logf) {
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
		if !alive[r.OwnerPID] || (r.OwnerStarted != "" && !snapshot.SameStart(r.OwnerStarted, now)) {
			logf.err("clearing the resume of "+string(r.PaneID), agent.ClearResume(st, r.PaneID))
		}
	}
}

// endAgent ends the pane's open agent, started by startedBy, as of
// endedAt: its Claude quit without SessionEnd. Its calls in flight go with
// it (turn.Quit), so an agent reopened later starts with none seen.
func endAgent(st *sqlite.Store, paneID pane.ID, startedBy, endedAt time.Time) error {
	id, open, err := agent.Current(st, paneID)
	if err != nil || !open {
		return err
	}
	if err := agent.EndIn(st.DB, paneID, startedBy, endedAt); err != nil {
		return err
	}
	if _, still, err := agent.Current(st, paneID); err != nil || still {
		return err // started since: it isn't the one that quit
	}
	return turn.Quit(st.DB, id)
}
