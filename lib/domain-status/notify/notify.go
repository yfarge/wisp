package notify

import (
	"context"
	"errors"
	"strings"
	"time"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-platform-notification/channel"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/notify/internal/db"
	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// Delay is how long a status must hold before it's notified.
const Delay = 2 * time.Second

// Late is how far past due a pending row may be and still be delivered. A
// row later than that is dropped undelivered: its waker never ran.
const Late = 30 * time.Second

// Schedule reads the pane's status. If it is needs you or done, Schedule
// records it as pending until its since + Delay, keyed by its agent or
// setup run. It keeps a pending row whose status_since is newer.
func Schedule(st *sqlite.Store, paneID pane.ID) error {
	return ScheduleIn(st.DB, paneID)
}

// ScheduleIn is Schedule in the caller's transaction, so the note goes
// with the change that owes it.
func ScheduleIn(tx sqlite.Tx, paneID pane.ID) error {
	p, err := status.GetIn(tx, paneID)
	if err != nil || p == nil || !Owed(p.Status) {
		return err
	}
	o, ok, err := ownerOf(tx, p)
	if err != nil || !ok {
		return err
	}
	return schedule(tx, o, paneID, p.StatusSince)
}

// schedule records a pending row for o's status since since, in pane
// paneID, unless o's pending row has a newer since.
func schedule(tx sqlite.Tx, o owner, paneID pane.ID, since time.Time) error {
	q := db.New(tx)
	if o.runID != 0 {
		return q.ScheduleForRun(background, runParams(o.runID, paneID, since))
	}
	return q.ScheduleForAgent(background, agentParams(o.agentID, paneID, since))
}

// Drop deletes the pane's pending row: you are looking at the pane.
func Drop(st *sqlite.Store, paneID pane.ID) error {
	return DropIn(st.DB, paneID)
}

// DropIn is Drop in the caller's transaction.
func DropIn(q sqlite.DBTX, paneID pane.ID) error {
	return db.New(q).DropPane(background, string(paneID))
}

// Look reads a tmux pane: its session's name, and whether you're looking at it.
type Look func(tmuxPane string) (session string, looking bool, err error)

// Deliver deletes every row due by now, in one transaction. Then it
// requests a note for each row that is:
//   - no more than Late past due;
//   - for a pane whose status still has the row's owner and since,
//     and is needs you or done;
//   - for a pane with a tmux pane, that look says you aren't looking at.
//
// It returns the errors of reading the store and of the requests, joined.
func Deliver(st *sqlite.Store, now time.Time, look Look, r *channel.Requests) error {
	rows, err := db.New(st.DB).ClaimDue(background, sqlite.Stamp(now))
	if err != nil {
		return err
	}
	var errs []error
	for _, row := range rows {
		pend, err := fromRow(row)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		n, ok, err := note(st, now, look, pend)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if ok {
			errs = append(errs, r.Request(n))
		}
	}
	return errors.Join(errs...)
}

// note builds the note a claimed row is owed, if it's still owed.
func note(st *sqlite.Store, now time.Time, look Look, row pending) (channel.Note, bool, error) {
	if now.Sub(row.due) > Late {
		return channel.Note{}, false, nil // its waker never ran
	}
	p, err := status.Get(st, row.paneID)
	if err != nil || p == nil || !Owed(p.Status) || sqlite.Stamp(p.StatusSince) != row.since || p.TmuxPane == "" {
		return channel.Note{}, false, err // it changed since, or it's gone
	}
	o, ok, err := ownerOf(st.DB, p)
	if err != nil || !ok || o != row.owner {
		return channel.Note{}, false, err // another agent or run holds it now
	}
	session, looking, err := look(p.TmuxPane)
	if err != nil || looking {
		return channel.Note{}, false, nil // tmux can't read it, so it's gone; or you're looking
	}
	msg := status.Describe(p.Status, p.Reason)
	if a, err := agent.Get(st, p.ID); err == nil && a.Title != "" {
		msg += " · " + a.Title
	}
	return channel.Note{Title: session, Message: msg, Pane: p.TmuxPane, Mood: Mood(p.Status, p.Reason)}, true, nil
}

// Mood picks Wisp's face for a notification.
func Mood(s status.Status, reason string) string {
	switch {
	case s == status.Done:
		return channel.MoodDone
	case strings.HasPrefix(reason, status.ReasonFailed) || reason == status.ReasonSetupFailed: // "failed: rate_limit"
		return channel.MoodFailed
	}
	return channel.MoodNeedsYou
}

// Owed reports whether a status is one you're notified of.
func Owed(s status.Status) bool { return s == status.NeedsYou || s == status.Done }

// owner is whose status a pending row is: an agent's or a setup run's.
type owner struct {
	agentID agent.ID
	runID   int64
}

// ownerOf is whose status the pane shows: its setup run's when it names
// one, otherwise its open agent's. ok is false when it has neither.
func ownerOf(q sqlite.Tx, p *status.Pane) (o owner, ok bool, err error) {
	if p.SetupRunID != 0 {
		return owner{runID: p.SetupRunID}, true, nil
	}
	id, open, err := agent.CurrentIn(q, p.ID)
	if err != nil || !open {
		return owner{}, false, err
	}
	return owner{agentID: id}, true, nil
}
