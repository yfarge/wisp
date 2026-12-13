package report

import (
	"errors"
	"fmt"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Logf records what went wrong on the way, when it doesn't stop a hook.
type Logf func(format string, args ...any)

func (l Logf) err(what string, err error) {
	if err != nil && l != nil {
		l("%s: %v", what, err)
	}
}

// PaneOf reads a tmux pane's tags as its pane's id and its task's id and
// name: "" for each it can't name. A tag set before migration 16 holds a
// display id, which is looked up. A session tag names a task only while
// the task is there, and the task is named by its session's tmux name.
// It never re-tags. It still gives what it read when a later read fails.
func PaneOf(q sqlite.Tx, wsPane, wsSession string) (paneID, taskID, name string, err error) {
	id, err := pane.ResolveTag(q, wsPane)
	if err != nil {
		err = fmt.Errorf("reading the pane: %w", err) // no pane
	}
	t, terr := SessionTask(q, wsSession)
	if terr != nil || t == "" {
		return string(id), "", "", errors.Join(err, terr)
	}
	s, serr := session.GetIn(q, t.Qid())
	if serr != nil {
		err = errors.Join(err, fmt.Errorf("reading the task's session: %w", serr)) // the task without its name
	}
	return string(id), string(t), s.Name, err
}

// SessionTask is the task a session tag names, "" for none: no tag, a tag
// that isn't a task's, or a task that's gone.
func SessionTask(q sqlite.Tx, tag string) (task.ID, error) {
	sid, err := session.ResolveTag(q, tag)
	if err != nil {
		return "", fmt.Errorf("reading the session's task: %w", err)
	}
	if sid == "" {
		return "", nil
	}
	id, err := task.ParseID(string(sid))
	if err != nil {
		return "", nil // a tag that isn't a task's names none
	}
	ok, err := task.Exists(q, id)
	if err != nil {
		return "", fmt.Errorf("reading the session's task: %w", err)
	}
	if !ok {
		return "", nil
	}
	return id, nil
}

// Claim tags a tmux pane with id unless it's tagged already, and returns
// the tag it holds, as tmux has it.
type Claim func(tmuxPane, id string) (string, error)

// Tag gives a pane in a wisp session that has no @ws_pane yet a new pane
// id, through claim: tmux hooks, wisp and wispd may tag a new pane at
// once, and the first id set is the pane's. A pane outside a wisp session,
// or one tagged already, is left as it is.
func Tag(p tmux.Pane, claim Claim) (tmux.Pane, error) {
	if p.WsSession == "" || p.WsPane != "" {
		return p, nil
	}
	id, err := claim(p.ID, string(qid.NewOf[qid.Pane](time.Now())))
	if err != nil {
		return p, err
	}
	p.WsPane = id
	return p, nil
}

// Register tags a pane in a wisp session (Tag) and records it. It returns
// the pane, with WsPane "" when it isn't in a wisp session. p's tags are
// qids.
func Register(q sqlite.Execer, p tmux.Pane, claim Claim) (tmux.Pane, error) {
	p, err := Tag(p, claim)
	if err != nil || p.WsSession == "" {
		return p, err
	}
	return p, pane.RegisterIn(q, pane.Pane{ID: pane.ID(p.WsPane), SessionID: qid.Qid(p.WsSession), TmuxPane: p.ID, Window: p.Window})
}

// HeldBy is the agent whose token claim holds: one that is open, holds a
// token, and whose hash the claim's secret matches. "" for none.
func HeldBy(q sqlite.DBTX, claim agentcaller.TokenClaim) (agent.ID, error) {
	if !claim.WellFormed {
		return "", nil
	}
	a, ok, err := agent.ByID(q, agent.ID(claim.AgentID))
	if err != nil || !ok || !a.Open || !a.HasToken || !claim.Matches(a.TokenHash) {
		return "", err
	}
	return a.ID, nil
}

// DeadTokens names, by their place in held, the tokens that don't hold for
// the pane's open agent: they name another agent, or one with no token,
// or don't match its hash. With no open agent, none holds.
func DeadTokens(q sqlite.Tx, paneID pane.ID, held []agentcaller.HeldToken) ([]int, error) {
	dead := []int{}
	if len(held) == 0 {
		return dead, nil
	}
	cur, open, err := agent.CurrentIn(q, paneID)
	if err != nil {
		return nil, err
	}
	var a agent.Agent
	if open {
		if a, open, err = agent.ByID(q, cur); err != nil {
			return nil, err
		}
	}
	for i, h := range held {
		if !open || !a.Open || !a.HasToken || h.AgentID != string(cur) || !h.Holds(a.TokenHash) {
			dead = append(dead, i)
		}
	}
	return dead, nil
}
