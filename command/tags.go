package command

import (
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	statusreport "wisp/lib/domain-status/report"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// wisp tags each session it makes with @ws_session, its task's id, and
// each pane in it with @ws_pane, the pane's id. command reads the tags only
// here: a tag set before migration 16 holds a display id, and the rest of
// command gets qids.
const (
	sessionTag = session.Tag
	paneTag    = pane.Tag
)

// resolveTags gives p's tags as qids (report.ResolveTags): a tag set
// before migration 16 holds a display id, and a pane tag that names no row
// is replaced in tmux by a new pane qid.
func resolveTags(st *sqlite.Store, p tmux.Pane) (tmux.Pane, error) {
	return statusreport.ResolveTags(st.DB, p, setPaneTag, hookLogf)
}

// paneInfo reads one pane, with its tags as qids.
func paneInfo(st *sqlite.Store, target string) (tmux.Pane, error) {
	return statusreport.PaneInfo(st.DB, target, tmux.PaneInfo, setPaneTag, hookLogf)
}

// livePanes lists every pane on the server, with its tags as qids
// (report.LivePanes). It fails rather than leave a pane whose id isn't
// known: it would look gone, and its agent with it.
func livePanes(st *sqlite.Store) ([]tmux.Pane, error) {
	return statusreport.LivePanes(st.DB, listPanes, setPaneTag, hookLogf)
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
