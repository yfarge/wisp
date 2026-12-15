package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"wisp/lib/common/proc"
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

// resumeDeps is resume's Deps over st, with tmux's panes and tags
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
// panes through tmux (resolveTags, resumeDeps).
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

// listPanes is tmux's pane list, with each pane's tags as tmux has them.
var listPanes = tmux.ListPanes

// setPaneTag tags a pane with its id.
func setPaneTag(tmuxPane, id string) error { return tmux.SetPaneOption(tmuxPane, pane.Tag, id) }

// processes is ps's process table, nil when ps fails.
func processes() []proc.Proc {
	procs, _ := process.Procs(context.Background())
	return procs
}

// hookLogf adds a line to hook.log in this test process's state folder,
// as the CLI logs what fails along the way. No test reads it.
func hookLogf(format string, args ...any) {
	path := filepath.Join(filepath.Dir(sqlite.DefaultPath()), "logs", "hook.log")
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
}
