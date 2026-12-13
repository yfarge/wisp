package command

import (
	"fmt"
	"strings"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// wisp tags each session it makes with @ws_session, its task's id, and
// each pane in it with @ws_pane, the pane's id. command reads the tags only
// here: a tag set before migration 16 holds a display id, and the rest of
// command gets qids.
const (
	sessionTag = "@ws_session"
	paneTag    = "@ws_pane"
)

// resolveTags gives p's tags as qids. A tag set before migration 16 holds a
// display id: it is looked up, and tmux is left as it is. A pane tag that
// names no row is replaced in tmux by a new pane qid (wisp never recorded
// that pane, so a rollback loses nothing); a session tag that names no task
// becomes "". A qid tag costs no query.
func resolveTags(st *sqlite.Store, p tmux.Pane) (tmux.Pane, error) {
	taskID, err := resolveSessionTag(st, p.WsSession)
	if err != nil {
		return p, err
	}
	p.WsSession = string(taskID)
	p.WsPane, err = resolvePaneTag(st, p.ID, p.WsPane)
	return p, err
}

// resolveSessionTag is the id of the task a @ws_session tag names, "" when
// it names none: session.ResolveTag's session, whose id is its task's.
func resolveSessionTag(st *sqlite.Store, tag string) (task.ID, error) {
	id, err := session.ResolveTag(st.DB, tag)
	if err != nil || id == "" {
		return "", err
	}
	taskID, err := task.ParseID(string(id))
	if err != nil {
		return "", nil // a tag that isn't a task's names none
	}
	return taskID, nil
}

// resolvePaneTag is the id of the pane a tmux pane's @ws_pane tag names,
// as pane.ResolveTag reads it. A tag that names no row is replaced by a new
// pane qid. When tmux won't take the new tag, the pane is left with no id,
// as an untagged one is: no row names it, so nothing recorded depends on
// it.
func resolvePaneTag(st *sqlite.Store, tmuxPane, tag string) (string, error) {
	id, err := pane.ResolveTag(st.DB, tag)
	if err != nil || id != "" || tag == "" {
		return string(id), err
	}
	newID := string(qid.NewOf[qid.Pane](time.Now()))
	if err := setPaneOption(tmuxPane, paneTag, newID); err != nil {
		logErr("tagging pane "+tmuxPane, err)
		return "", nil
	}
	return newID, nil
}

// paneArg is the qid of the pane a detached helper (_watch-agent)
// was given. One started by a build from before migration 16, and still
// running after the install, holds a display id: it is looked up. "" when
// no pane has it.
func paneArg(st *sqlite.Store, arg string) (string, error) {
	if _, err := qid.ParseOf[qid.Pane](arg); err == nil {
		return arg, nil
	}
	id, err := pane.ByDisplayID(st.DB, arg)
	return string(id), err
}

// paneInfo reads one pane, with its tags as qids.
func paneInfo(st *sqlite.Store, target string) (tmux.Pane, error) {
	p, err := tmux.PaneInfo(target)
	if err != nil {
		return p, err
	}
	return resolveTags(st, p)
}

// livePanes lists every pane on the server, with its tags as qids. It
// fails when tmux can't list them or a tag can't be looked up, rather than
// leave a pane whose id isn't known: it would look gone, and its agent
// with it.
func livePanes(st *sqlite.Store) ([]tmux.Pane, error) {
	panes, err := listPanes()
	if err != nil {
		return nil, err
	}
	for i := range panes {
		if panes[i], err = resolveTags(st, panes[i]); err != nil {
			return nil, err
		}
	}
	return panes, nil
}

// claimPaneTag tags a pane with id unless it's tagged already, and returns
// the tag it holds, as tmux has it.
func claimPaneTag(tmuxPane, id string) (string, error) {
	return tmux.ClaimPaneOption(tmuxPane, paneTag, id)
}

// setPaneTag tags a pane with its id.
func setPaneTag(tmuxPane, id string) error { return setPaneOption(tmuxPane, paneTag, id) }

// listPanes and setPaneOption are tmux's, and tests stand in for them.
var (
	listPanes     = tmux.ListPanes
	setPaneOption = tmux.SetPaneOption
)

// setSessionTag tags a session with its task's id.
func setSessionTag(session string, taskID task.ID) error {
	return tmux.SetSessionOption(session, sessionTag, string(taskID))
}

// tagIfUntagged tags session, the task's session found by its name, with
// the task's id when no running session is tagged with it: one made
// before sessions were tagged. wisp migrate and wisp archive stop only
// the tagged session, so they tag it first.
func tagIfUntagged(session string, taskID task.ID) error {
	if tmux.SessionWithID(string(taskID)) != "" {
		return nil
	}
	if err := setSessionTag(session, taskID); err != nil {
		return fmt.Errorf("tagging the session %s with its task's id: %w", session, err)
	}
	return nil
}

// sessionTagOf reads a session's @ws_session as tmux has it: "" when
// unset, a display id when set before migration 16.
func sessionTagOf(session string) string { return tmux.SessionOption(session, sessionTag) }

// tagNames reports whether a session tag names the task: its qid, or the
// display id a tag set before migration 16 holds.
func tagNames(tag string, taskID task.ID) bool {
	return tag != "" && (tag == string(taskID) || tag == taskID.DisplayID())
}

// wsTagsOf reads a tmux pane's @ws_pane and its session's @ws_session as
// tmux has them, in one call: each is "" outside wisp's panes and sessions,
// and both are outside tmux.
var wsTagsOf = func(tmuxPane string) (wsPane, wsSession string) {
	out, err := tmux.DisplayMessage(tmuxPane, "#{"+paneTag+"}\t#{"+sessionTag+"}")
	if err != nil {
		return "", ""
	}
	wsPane, wsSession, _ = strings.Cut(out, "\t")
	return wsPane, wsSession
}

// snapshotFormat is what captureSnapshots lists of each pane, its tags
// among them. It resolves them with resolveTags.
const snapshotFormat = "#{session_name}\t#{" + sessionTag + "}\t#{window_id}\t#{window_name}\t#{window_layout}\t#{window_active}\t" +
	"#{pane_id}\t#{" + paneTag + "}\t#{pane_current_path}\t#{pane_pid}\t#{pane_active}\t#{session_activity}"
