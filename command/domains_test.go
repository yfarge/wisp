package command

import (
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/snapshot"
	statusreport "wisp/lib/domain-status/report"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// The domains' dependencies over a store, wired as wispd wires them, for
// the tests that drive the domains from this package's sandbox: no
// command opens the store, so the shipped build has none of these.

// storeLookups are caller.Decide's store reads, from st, as wispd's edge
// reads them.
func storeLookups(st *sqlite.Store) agentcaller.Lookups {
	return agentcaller.Lookups{
		AgentByID: func(id agent.ID) (agent.Agent, bool, error) { return agent.ByID(st.DB, id) },
		OpenAgentInPane: func(paneID string) (agent.ID, bool, error) {
			return agent.Current(st, pane.ID(paneID))
		},
		PaneOf: func(_, wsPane, wsSession string) (string, string, string, error) {
			return statusreport.PaneOf(st.DB, wsPane, wsSession)
		},
	}
}

// resumeDeps is resume's Deps over st, with this package's tmux stand-ins
// (listPanes, setPaneTag) and hook.log for what fails along the way.
func resumeDeps(st *sqlite.Store, cfg resume.Config) resume.Deps {
	return resume.Deps{Store: st, Config: cfg, Exe: process.Self(), Logf: hookLogf,
		ListPanes: func() ([]tmux.Pane, error) { return listPanes() }, SetPaneTag: setPaneTag}
}

// resolveTags gives p's tags as qids (report.ResolveTags): a tag set
// before migration 16 holds a display id, and a pane tag that names no row
// is replaced in tmux by a new pane qid.
func resolveTags(st *sqlite.Store, p tmux.Pane) (tmux.Pane, error) {
	return statusreport.ResolveTags(st.DB, p, setPaneTag, hookLogf)
}

// testCapturer is snapshot's Capturer over st, reading and registering
// panes through this package's tmux stand-ins.
func testCapturer(st *sqlite.Store) snapshot.Capturer {
	return snapshot.Capturer{
		Resolve: func(p tmux.Pane) (tmux.Pane, error) { return resolveTags(st, p) },
		Register: func(tmuxPane string) (string, error) {
			p, err := resumeDeps(st, resume.Config{}).RegisterPane(tmuxPane)
			return p.WsPane, err
		},
		Logf: hookLogf,
	}
}
