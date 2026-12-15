package snapshot

import (
	"context"
	"strconv"
	"strings"
	"time"

	"wisp/lib/common/proc"
	"wisp/lib/common/qid"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// captureFormat is what Capture lists of each pane, its tags among them.
const captureFormat = "#{session_name}\t#{" + session.Tag + "}\t#{window_id}\t#{window_name}\t#{window_layout}\t#{window_active}\t" +
	"#{pane_id}\t#{" + pane.Tag + "}\t#{pane_current_path}\t#{pane_pid}\t#{pane_active}\t#{session_activity}"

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
func (c Capturer) Capture(st *sqlite.Store, procs []proc.Proc) {
	c.CaptureContext(context.Background(), st, procs)
}

// CaptureContext is Capture, killing its tmux reads once ctx ends: then
// the last snapshots stand. Resolve and Register take no ctx.
func (c Capturer) CaptureContext(ctx context.Context, st *sqlite.Store, procs []proc.Proc) {
	server, err := tmux.DisplayMessageContext(ctx, "", "#{start_time}")
	if err != nil || server == "" {
		return // tmux isn't running: the last snapshot stands
	}
	out, err := tmux.ListAllPanesContext(ctx, captureFormat)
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
		if sid == "" || pane.IsSetupWindow(winName) {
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

// CaptureNow is Capture with the process table read now (process.Procs).
// One ps can't give is logged, and the snapshots are taken without it.
func (c Capturer) CaptureNow(st *sqlite.Store) {
	procs, err := process.Procs(context.Background())
	if err != nil {
		c.logf("reading the process table for the snapshots: %v", err)
	}
	c.Capture(st, procs)
}

func (c Capturer) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}
