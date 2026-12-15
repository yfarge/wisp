package report

import (
	"errors"
	"fmt"
	"time"

	"wisp/lib/common/actor"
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
func DeadTokens(q sqlite.Tx, paneID pane.ID, held []actor.HeldToken) ([]int, error) {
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

// SetTag sets a tmux pane's @ws_pane tag to id.
type SetTag func(tmuxPane, id string) error

// ResolveTags gives p's tags, as tmux holds them, as qids: the CLI's and
// the check's reading, which re-tags. A tag set before migration 16 holds
// a display id: it is looked up, and tmux is left as it is. A pane tag
// that names no row is replaced in tmux, through set, by a new pane qid
// (wisp never recorded that pane, so a rollback loses nothing); a session
// tag that names no task becomes "". A qid tag costs no query.
func ResolveTags(q sqlite.Tx, p tmux.Pane, set SetTag, logf Logf) (tmux.Pane, error) {
	sid, err := session.ResolveTag(q, p.WsSession)
	if err != nil {
		return p, err
	}
	p.WsSession = ""
	if sid != "" {
		if taskID, err := task.ParseID(string(sid)); err == nil { // a tag that isn't a task's names none
			p.WsSession = string(taskID)
		}
	}
	p.WsPane, err = resolvePaneTag(q, p.ID, p.WsPane, set, logf)
	return p, err
}

// resolvePaneTag is the id of the pane a tmux pane's @ws_pane tag names,
// as pane.ResolveTag reads it. A tag that names no row is replaced by a new
// pane qid. When tmux won't take the new tag, the pane is left with no id,
// as an untagged one is: no row names it, so nothing recorded depends on
// it.
func resolvePaneTag(q sqlite.Tx, tmuxPane, tag string, set SetTag, logf Logf) (string, error) {
	id, err := pane.ResolveTag(q, tag)
	if err != nil || id != "" || tag == "" {
		return string(id), err
	}
	newID := string(qid.NewOf[qid.Pane](time.Now()))
	if err := set(tmuxPane, newID); err != nil {
		logf.err("tagging pane "+tmuxPane, err)
		return "", nil
	}
	return newID, nil
}

// PaneInfo reads one tmux pane with read, its tags as qids (ResolveTags).
func PaneInfo(q sqlite.Tx, target string, read func(target string) (tmux.Pane, error), set SetTag, logf Logf) (tmux.Pane, error) {
	p, err := read(target)
	if err != nil {
		return p, err
	}
	return ResolveTags(q, p, set, logf)
}

// LivePanes lists every pane of the tmux server with list, its tags as
// qids (ResolveTags). It fails when tmux can't list them or a tag can't be
// looked up, rather than leave a pane whose id isn't known: it would look
// gone, and its agent with it.
func LivePanes(q sqlite.Tx, list func() ([]tmux.Pane, error), set SetTag, logf Logf) ([]tmux.Pane, error) {
	panes, err := list()
	if err != nil {
		return nil, err
	}
	for i := range panes {
		if panes[i], err = ResolveTags(q, panes[i], set, logf); err != nil {
			return nil, err
		}
	}
	return panes, nil
}
