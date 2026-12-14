package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-platform-events/consumer"
	"wisp/lib/domain-platform-events/log"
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
// row later than that is dropped undelivered: wispd wasn't running to
// deliver it.
const Late = 30 * time.Second

// ConsumerName is the status/notify consumer's name, its place in the
// event log.
const ConsumerName = "status/notify"

// Consumer is the status/notify consumer: it reads status.changed and,
// for a change that asks to notify (its notify) into a status you're
// notified of (Owed), records the note as pending until the change's
// since + Delay, keyed by the status's owner, an agent or a setup run. It
// runs in the transaction that moves its place, so each change's note is
// scheduled once. A pending row whose since is newer is kept.
func Consumer() consumer.Consumer {
	return consumer.Consumer{Name: ConsumerName, Types: []string{status.Changed}, Handle: handle}
}

// handle schedules the note a status.changed event owes, in tx.
func handle(_ context.Context, tx sqlite.Tx, e log.Envelope) error {
	var c status.ChangedPayload
	if err := json.Unmarshal(e.Payload, &c); err != nil {
		return fmt.Errorf("event %s's change: %w", e.ID, err)
	}
	o := owner{agentID: c.AgentID, runID: c.SetupRun}
	if !c.Notify || !Owed(c.To) || o == (owner{}) {
		return nil
	}
	return schedule(tx, o, c.PaneID, e.ProducedAt)
}

// schedule records a pending row for o's status since since, in pane
// paneID, unless o's pending row has a newer since.
func schedule(tx sqlite.Tx, o owner, paneID pane.ID, since time.Time) error {
	q := db.New(tx)
	if o.runID != "" {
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

// Deliver claims every row due by now, deleting them in one statement,
// so two passes at once never both get a row. Then, with no transaction
// open, it builds the note each row is owed when it is:
//   - no more than Late past due;
//   - for a pane whose status still has the row's owner and since,
//     and is needs you or done;
//   - for a pane with a tmux pane, that look says you aren't looking at.
//
// It records notification.requested for those, as of now, in one
// transaction, and gives how many. A crash between the claim and the
// record loses those notes. It returns the errors of reading the store,
// joined.
func Deliver(st *sqlite.Store, now time.Time, look Look) (int, error) {
	rows, err := db.New(st.DB).ClaimDue(background, sqlite.Stamp(now))
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	var errs []error
	var notes []channel.Note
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
			notes = append(notes, n)
		}
	}
	if len(notes) > 0 {
		errs = append(errs, request(st, notes, now))
	}
	return len(notes), errors.Join(errs...)
}

// request records notification.requested for each note, in one
// transaction.
func request(st *sqlite.Store, notes []channel.Note, at time.Time) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	for _, n := range notes {
		if err := channel.Request(tx, n, at); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// note builds the note a claimed row is owed, if it's still owed.
func note(st *sqlite.Store, now time.Time, look Look, row pending) (channel.Note, bool, error) {
	if now.Sub(row.due) > Late {
		return channel.Note{}, false, nil // wispd wasn't running when it was due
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

// owner is whose status a pending row is: an agent's or a setup run's,
// domain-setup's run id held as a plain qid.
type owner struct {
	agentID agent.ID
	runID   qid.Qid
}

// ownerOf is whose status the pane shows: its setup run's when it names
// one, otherwise its open agent's. ok is false when it has neither.
func ownerOf(q sqlite.Tx, p *status.Pane) (o owner, ok bool, err error) {
	if p.SetupRunID != "" {
		return owner{runID: p.SetupRunID}, true, nil
	}
	id, open, err := agent.CurrentIn(q, p.ID)
	if err != nil || !open {
		return owner{}, false, err
	}
	return owner{agentID: id}, true, nil
}
