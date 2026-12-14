package report

import (
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Owner is the agent's own process, as its hook found it among its
// parents.
type Owner struct {
	PID     int
	Started string // its start time, so a reused pid isn't taken for it
	Args    []string
}

// Hook is one Claude hook to apply to a pane.
type Hook struct {
	Event string
	Input claude.Input
	// At is when the hook ran. Every change it makes is as of At, so a
	// hook that arrives late changes nothing newer. Zero is now.
	At time.Time
	// Posted is whether the hook waits for its answer. A spooled one has
	// nobody to answer: UserPromptSubmit then gives no title answer and
	// records no reminder.
	Posted bool
	// Held is the agent whose token the hook's caller holds: a Claude wisp
	// agent started. Its SessionStart keeps that agent while it's the
	// pane's, whatever Claude's source.
	Held agent.ID
	// Owner is the agent's process, which SessionStart records its resume
	// command from; nil when the hook found none.
	Owner *Owner
	// Cwd is the folder the hook ran in, for a resume command when Claude
	// sends none.
	Cwd string
}

// Result is what ApplyHook did, for its caller's answer and the work after
// the commit (After).
type Result struct {
	// Pane is the pane it applied to, with its tags as qids; WsPane is ""
	// when the hook's pane isn't a wisp task's.
	Pane    tmux.Pane
	Changed Changed
	// Started is the agent SessionStart recorded or kept: the pane's agent
	// that the env file's tokens are judged against.
	Started agent.ID
	// Stdout is what the hook prints for Claude: UserPromptSubmit's title
	// answer, a line of JSON.
	Stdout string
	// transcript is the conversation whose transcript After reads; isNew
	// says it was SessionStart's, which After records with conversation.New.
	transcript *agent.Info
	isNew      bool
	// prune is the worktree whose old setup runs After prunes: a setup
	// run's end was recorded (FinishSetup).
	prune worktree.ID
}

// ApplyHook applies a Claude hook to tmux pane p, whose tags are as tmux
// holds them, in the caller's transaction. It reads neither tmux nor ps:
// what only the hook could read comes in h. It follows Claude's events:
//   - SessionStart records the pane's agent (agent.StartIn, from Claude's
//     source; a subagent's is no agent's) and its resume command, from
//     h.Owner. Held keeps the agent its caller holds the token of.
//   - CwdChanged keeps the agent's resume folder current.
//   - A status event changes the pane's status (status.Map), as of h.At:
//     a pane with no agent gets one, unless the change is older than the
//     pane's agent or the end of its last one. It touches the task; the
//     status.changed it records carries whether a note is asked for.
//   - SessionEnd, other than /clear's and /resume's, ends the pane's agent.
//   - The pane's open agent's calls in flight follow the hook (Decision
//     37): a call's PostToolUse or PostToolUseFailure ends it, or marks
//     it background when its result says so, a PermissionRequest
//     approves the one unapproved call its fingerprint matches, Stop ends
//     the turn's, and SessionEnd the conversation's, or forgets all when
//     Claude quit. A SessionStart of a Claude that started or resumed a
//     conversation forgets what was seen (turn.Restarted). A hook with an
//     agent_id is a subagent's; one with only an agent_type, a main
//     session started with --agent, is the Claude's own.
//   - UserPromptSubmit records turn.started; when posted, it answers with
//     the title (TitleAnswer). Stop records turn.ended.
//   - SessionStart and Stop record the conversation; its transcript is
//     read after the commit (After), not in the transaction.
//
// The events it records name the hook's agent, task and pane as their
// source. A pane outside a wisp task's session is left alone.
func ApplyHook(tx *sql.Tx, p tmux.Pane, h Hook, logf Logf) (Result, error) {
	paneID, taskID, name, err := PaneOf(tx, p.WsPane, p.WsSession)
	if err != nil {
		return Result{}, err
	}
	if paneID == "" || taskID == "" {
		return Result{}, nil
	}
	p.WsPane, p.WsSession = paneID, taskID
	res := Result{Pane: p}
	in, at := h.Input, h.At
	when := at
	if when.IsZero() {
		when = time.Now()
	}
	by := log.Source{Kind: actor.Agent, TaskID: taskID, Task: name, Pane: paneID}
	act := status.Map(h.Event, in)
	// Claude quit: its calls go with it. A subagent's hook has an agent_id;
	// a main session started with --agent has only an agent_type.
	quit := h.Event == "SessionEnd" && in.Reason != "clear" && in.Reason != "resume" && in.AgentID == ""

	// The calls in flight first, by the pane's open agent before this hook
	// ends it: they tell a ! command from the agent's own (Decision 37).
	if keepsCalls(h.Event) {
		cur, open, err := agent.CurrentIn(tx, pane.ID(paneID))
		if err != nil {
			return Result{}, err
		}
		if open {
			if err := callsOf(tx, cur, h.Event, in, when, quit); err != nil {
				return Result{}, err
			}
		}
	}

	// Resume records come first: a compaction's SessionStart changes no
	// status but may change the conversation.
	applies := true // the hook isn't older than the pane's agent
	stale := false  // a SessionStart older than the agent's current conversation
	switch h.Event {
	case "SessionStart":
		// A subagent's hook has an agent_id; a main session started with
		// --agent has only an agent_type, and is a Claude like any other.
		if in.AgentID == "" {
			id, ok, err := startClaude(tx, p, h)
			if err != nil {
				return Result{}, err
			}
			res.Started, applies = id, ok
			if ok && restarts(in) {
				if err := turn.Restarted(tx, id, when); err != nil {
					return Result{}, err
				}
			}
			if ok && !at.IsZero() {
				if stale, err = conversation.EnteredAfter(tx, pane.ID(paneID), at); err != nil {
					return Result{}, err
				}
			}
			if ok && !stale {
				logf.err("recording the resume command", recordClaude(tx, pane.ID(paneID), h))
			}
		}
	case "CwdChanged":
		cwd := in.NewCwd
		if cwd == "" {
			cwd = in.Cwd
		}
		logf.err("recording the working folder", agent.SetResumeCwdIn(tx, pane.ID(paneID), cwd))
	}
	if act.Kind == status.KindIgnore || !applies {
		return res, nil
	}

	c := status.Change{Status: act.Status, Reason: act.Reason, Agent: "claude", Source: status.SourceHook, Notify: true, At: at, By: &by}
	if act.Kind == status.KindClear {
		c.Status, c.Reason = status.None, ""
	}
	res.Changed, err = change(tx, p, c, agent.SourceHook, "", logf)
	if err != nil {
		return Result{}, err
	}
	owner := res.Changed.Agent
	if owner == "" && act.Kind != status.KindClear {
		return res, nil // a late hook: no agent of its own to go on with
	}

	// Claude quit: its agent ends. /clear and /resume end a session too,
	// but the same agent goes on in another conversation.
	if quit {
		if err := agent.EndIn(tx, pane.ID(paneID), when, when); err != nil {
			return Result{}, err
		}
	}

	tr := turn.Turn{AgentID: owner, PaneID: pane.ID(paneID), SessionID: in.SessionID}
	by.AgentID = string(owner)
	switch {
	case h.Event == "UserPromptSubmit":
		if err := turn.Record(tx, turn.Started, tr, by, when); err != nil {
			return Result{}, err
		}
		if h.Posted {
			res.Stdout = TitleAnswer(tx, task.ID(taskID), pane.ID(paneID), logf)
		}
	case act.Kind == status.KindStop || h.Event == "StopFailure":
		if err := turn.Record(tx, turn.Ended, tr, by, when); err != nil {
			return Result{}, err
		}
	}

	if (h.Event == "SessionStart" && !stale) || act.Kind == status.KindStop {
		info := agent.Info{SessionID: in.SessionID, TranscriptPath: in.TranscriptPath}
		switch {
		case in.TranscriptPath != "" && h.Event == "SessionStart":
			// A resumed conversation has its title already: read after.
			logf.err("recording the conversation", conversation.NewIn(tx, pane.ID(paneID), info, at))
			res.transcript, res.isNew = &info, true
		case in.TranscriptPath != "":
			res.transcript = &info
		default:
			logf.err("recording the conversation", conversation.NewIn(tx, pane.ID(paneID), info, at))
		}
	}
	return res, nil
}

// startClaude records, on SessionStart, that Claude started in the pane:
// Claude's source says whether it's the pane's agent going on (/clear,
// compaction, a resume) or a new one. While the agent whose token the
// hook's caller holds is the pane's open agent, it goes on, whatever
// Claude's source. It gives the pane's agent after it, and whether the
// start applies: one older than the pane's agent, or than the pane's last
// status change when it has no agent (lateForPane), changes nothing.
func startClaude(tx *sql.Tx, p tmux.Pane, h Hook) (agent.ID, bool, error) {
	paneID := pane.ID(p.WsPane)
	if err := pane.RegisterIn(tx, pane.Pane{ID: paneID, SessionID: qid.Qid(p.WsSession), TmuxPane: p.ID, Window: p.Window}); err != nil {
		return "", false, err
	}
	if h.Held != "" {
		cur, open, err := agent.CurrentIn(tx, paneID)
		if err != nil {
			return "", false, err
		}
		if open && cur == h.Held {
			return cur, true, nil
		}
	}
	if late, err := lateForPane(tx, paneID, h.At); err != nil || late {
		return "", false, err
	}
	return agent.StartIn(tx, paneID, qid.Qid(p.WsSession), "claude", h.Input.Source, h.Input.SessionID, h.At)
}

// recordClaude records `claude --resume <id>` for the pane's agent, from
// the agent's process the hook found. A -p run, or a hook that found no
// process, records nothing.
func recordClaude(tx *sql.Tx, paneID pane.ID, h Hook) error {
	if h.Input.SessionID == "" || h.Owner == nil || h.Owner.PID == 0 {
		return nil
	}
	cmd, ok := claudeh.ClaudeResume(h.Owner.Args, h.Input.SessionID)
	if !ok {
		return nil
	}
	cwd := h.Input.Cwd
	if cwd == "" {
		cwd = h.Cwd
	}
	return agent.SetResumeIn(tx, paneID, agent.Resume{
		Command: cmd, Cwd: cwd, OwnerPID: h.Owner.PID, OwnerStarted: h.Owner.Started,
	})
}

// TitleAnswer is UserPromptSubmit's answer to Claude Code, a line of JSON,
// "" for none. It names the conversation as its agent asked: the answer
// sets it, as /rename would. With no name asked for, it reminds the agent
// to name it with the first message of a conversation and the first after
// the task's goal changes. It records what it answered in the caller's
// transaction.
func TitleAnswer(tx sqlite.Tx, taskID task.ID, paneID pane.ID, logf Logf) string {
	t, err := task.GetTaskIn(tx, taskID)
	if err != nil {
		return ""
	}
	ts, err := conversation.GetTitlesIn(tx, paneID, t.About)
	if err != nil {
		return ""
	}
	out := map[string]string{"hookEventName": "UserPromptSubmit"}
	switch {
	case ts.Pending != "":
		out["sessionTitle"] = ts.Pending
	case !ts.Checked:
		out["additionalContext"] = TitleReminder(ts.Shown, "")
	case ts.Goal != ts.CheckedGoal:
		out["additionalContext"] = TitleReminder(ts.Shown, ts.Goal)
	default:
		return ""
	}
	answer, err := json.Marshal(map[string]any{"hookSpecificOutput": out})
	if err != nil {
		return ""
	}
	if ts.Pending != "" {
		logf.err("recording the conversation's title", conversation.TitleSetIn(tx, paneID, ts.Pending))
	}
	logf.err("recording the title reminder", conversation.TitleCheckedIn(tx, paneID, ts.Goal))
	return string(answer) + "\n"
}

// TitleReminder is what wisp tells an agent, with the user's message, so
// it keeps its conversation's name current: shown is the name now, and
// goal the task's goal when it changed since the last reminder, else "".
func TitleReminder(shown, goal string) string {
	msg := "wisp: "
	if goal != "" {
		msg += "your task's goal is now " + strconv.Quote(goal) + ". "
	}
	if shown != "" {
		msg += "Your conversation is named " + strconv.Quote(shown) + ". "
	}
	return msg + `If that doesn't say what this conversation is doing now, name it with wisp title "<name>" (at most 30 characters), once you know.`
}

// After does what follows a hook's commit, outside its transaction: it
// redraws the window's icon when the status changed, and reads the
// conversation's transcript, which may be large, into the store.
func After(st *sqlite.Store, res Result, set SetIcon, logf Logf) {
	if res.Changed.Changed {
		RefreshIcon(st, res.Changed.Window, set)
	}
	if res.prune != "" {
		logf.err("pruning old setup runs", runs.Prune(st, res.prune))
	}
	if res.transcript == nil {
		return
	}
	info := *res.transcript
	t := claude.ReadTranscript(info.TranscriptPath)
	info.Title, info.Recap, info.RecapAt = t.Title, t.Recap, t.RecapAt
	info.LastPrompt, info.LastReply = t.LastPrompt, t.LastReply
	paneID := pane.ID(res.Pane.WsPane)
	if res.isNew {
		logf.err("recording the conversation", conversation.New(st, paneID, info))
		return
	}
	logf.err("saving the transcript", conversation.SaveTranscript(st, paneID, info))
}
