package snapshot

import (
	"strconv"
	"strings"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-session/pane"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// sessionTag is the tmux option wisp tags each session it makes with: its
// task's id.
const sessionTag = "@ws_session"

// captureFormat is what Capture lists of each pane, its tags among them.
const captureFormat = "#{session_name}\t#{" + sessionTag + "}\t#{window_id}\t#{window_name}\t#{window_layout}\t#{window_active}\t" +
	"#{pane_id}\t#{" + pane.Tag + "}\t#{pane_current_path}\t#{pane_pid}\t#{pane_active}\t#{session_activity}"

// SetupWindow is the name of the window a repo's setup runs in: "setup",
// or "<repo>:setup" in a task of several repos. Snapshots leave it out.
const SetupWindow = "setup"

// IsSetupWindow reports whether a window is a setup window.
func IsSetupWindow(name string) bool {
	return name == SetupWindow || strings.HasSuffix(name, ":"+SetupWindow)
}

// Capturer is what Capture reads tmux with and records panes through.
type Capturer struct {
	// Resolve gives a pane's tags as qids: a tag set before migration 16
	// holds a display id.
	Resolve func(tmux.Pane) (tmux.Pane, error)
	// Register tags a pane wisp hasn't tagged yet, records it, and gives
	// its pane id, "" when it isn't in a wisp session.
	Register func(tmuxPane string) (string, error)
	Logf     func(format string, args ...any)
}

// Capture saves each running wisp session's snapshot when it changed, and
// marks stopped the sessions this tmux server lost; setup windows aren't
// saved. procs is the process
// table, for each pane's foreground command. With no tmux server running,
// the last snapshots stand.
func (c Capturer) Capture(st *sqlite.Store, procs []Proc) {
	server, err := tmux.DisplayMessage("", "#{start_time}")
	if err != nil || server == "" {
		return // tmux isn't running: the last snapshot stands
	}
	out, err := tmux.ListAllPanes(captureFormat)
	if err != nil {
		return
	}
	snaps := map[string]*Snapshot{}   // by wisp session id
	lastWindow := map[string]string{} // the tmux window each session's last snapshot window came from
	live := map[qid.Qid]bool{}        // running sessions by id, so one renamed in tmux still runs
	var order []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 12 {
			continue
		}
		// A session whose tag can't be read would be marked stopped.
		p, err := c.Resolve(tmux.Pane{ID: f[6], WsSession: f[1], WsPane: f[7]})
		if err != nil {
			c.logf("reading the tags of pane %s: %v", f[6], err)
			return
		}
		sid, winID, winName, wsPane := p.WsSession, f[2], f[3], p.WsPane
		live[qid.Qid(sid)] = true
		if sid == "" || IsSetupWindow(winName) {
			continue
		}
		if wsPane == "" {
			id, err := c.Register(f[6])
			if err != nil {
				c.logf("registering pane %s: %v", f[6], err)
			}
			if id == "" {
				continue
			}
			wsPane = id
		}
		snap, ok := snaps[sid]
		if !ok {
			act, _ := strconv.ParseInt(f[11], 10, 64)
			snap = &Snapshot{Server: server, Activity: time.Unix(act, 0).UTC()}
			snaps[sid] = snap
			order = append(order, sid)
		}
		if lastWindow[sid] != winID {
			snap.Windows = append(snap.Windows, Window{Name: winName, Layout: f[4], Active: f[5] == "1"})
			lastWindow[sid] = winID
		}
		pid, _ := strconv.Atoi(f[9])
		w := &snap.Windows[len(snap.Windows)-1]
		w.Panes = append(w.Panes, Pane{ID: pane.ID(wsPane), Dir: f[8], Command: ForegroundCommand(pid, procs), Active: f[10] == "1"})
	}
	for _, sid := range order {
		if _, err := Save(st, qid.Qid(sid), *snaps[sid]); err != nil {
			c.logf("saving the snapshot of %s: %v", sid, err)
		}
	}
	if err := MarkGone(st, live, server); err != nil {
		c.logf("marking sessions gone: %v", err)
	}
}

func (c Capturer) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}
