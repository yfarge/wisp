package session

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// The services wisp's workflows call. Each checks the policy first, as the
// caller ctx carries (actor.With), and refuses with no caller
// (check.ErrNoCaller). key is the session's task's id.

// CreateRecord records the session of a new task, key, named tmuxName, in
// tx (Create). Starting a task is open to every caller: it checks
// task/create, which the policy doesn't list.
func CreateRecord(ctx context.Context, tx sqlite.Execer, key qid.Qid, tmuxName string) error {
	if err := check.Check(ctx, "task", "create", check.Facts{}); err != nil {
		return err
	}
	_, err := Create(tx, key, tmuxName)
	return err
}

// DeleteRecord deletes the session of the task key, and its snapshot, in
// tx (Delete). It checks task/remove on that task. A session already gone
// is fine.
func DeleteRecord(ctx context.Context, tx sqlite.Execer, key qid.Qid) error {
	if err := check.Check(ctx, "task", "remove", check.Facts{Task: string(key)}); err != nil {
		return err
	}
	return Delete(tx, key)
}

// RenameIn records, in tx, the session of the task key under its new
// tmux name, as wisp migrate and wisp rename move the task (Rename). It
// checks task/<why> on that task.
func RenameIn(ctx context.Context, tx sqlite.Execer, why check.Why, key qid.Qid, tmuxName string) error {
	if err := check.CheckWhy(ctx, why, string(key)); err != nil {
		return err
	}
	return Rename(tx, key, tmuxName)
}

// Stop ends the session tagged with the task key (Tagged), under whatever
// name it has now, and every agent in it. It checks session/stop on that
// task. None running is nil: a session that only has the task's name may
// not be wisp's, so Stop leaves it.
func Stop(ctx context.Context, key qid.Qid) error {
	if err := check.Check(ctx, "session", "stop", check.Facts{Task: string(key)}); err != nil {
		return err
	}
	name := Tagged(key)
	if name == "" {
		return nil
	}
	if err := tmux.KillSession(name); err != nil {
		return fmt.Errorf("stopping the session %s: %w", name, err)
	}
	return nil
}

// CloseRepoWindows closes a repo's windows, repo:<window>, in the task
// key's session, named name ("" for none). A session not running has none.
// A window that won't close doesn't stop the others; the error names each.
//
// It checks worktree/remove on the repo's worktree, worktreeID, added by
// the task addedByTask ("" for the user): what the worktree's record says,
// which session doesn't own, so the caller reads it.
func CloseRepoWindows(ctx context.Context, key qid.Qid, worktreeID qid.Qid, addedByTask, name, repo string) error {
	f := check.Facts{Task: string(key), Worktree: string(worktreeID), AddedByTask: addedByTask}
	if err := check.Check(ctx, "worktree", "remove", f); err != nil {
		return err
	}
	if name == "" || !tmux.SessionExists(name) {
		return nil
	}
	out, err := tmux.ListWindows(name, "#{window_id}\t#{window_name}")
	if err != nil {
		if !tmux.SessionExists(name) {
			return nil // it ended meanwhile
		}
		return fmt.Errorf("listing %s's windows: %w", name, err)
	}
	var failed []error
	for _, line := range strings.Split(out, "\n") {
		id, window, _ := strings.Cut(line, "\t")
		if !IsRepoWindow(window, repo) {
			continue
		}
		if err := tmux.KillWindow(id); err != nil {
			failed = append(failed, fmt.Errorf("couldn't close window %s: %v", window, err))
		}
	}
	return errors.Join(failed...)
}

// ClientsOn lists the terminals (tmux clients) showing the session name:
// none when no terminal shows it, or tmux can't say. A read: it checks
// nothing.
func ClientsOn(name string) []string {
	out, err := tmux.ListClients(name, "#{client_name}")
	if err != nil {
		return nil
	}
	var cs []string
	for _, c := range strings.Split(out, "\n") {
		if c = strings.TrimSpace(c); c != "" {
			cs = append(cs, c)
		}
	}
	return cs
}

// Moved is a terminal SwitchAway moved off a task's session: Client, its
// tmux client name, left showing the session To.
type Moved struct {
	Client string `json:"client"`
	To     string `json:"to"`
}

// SwitchAway moves the terminal client, showing the task key's session, to
// its last session, or the next, so stopping the session doesn't detach
// it, and says where to. It checks session/stop first. With no other
// session there is nowhere to go: tmux's error is its error, and the
// terminal stays.
func SwitchAway(ctx context.Context, key qid.Qid, client string) (Moved, error) {
	if err := check.Check(ctx, "session", "stop", check.Facts{Task: string(key)}); err != nil {
		return Moved{}, err
	}
	if err := tmux.SwitchToLast(client); err != nil {
		return Moved{}, err
	}
	return Moved{Client: client, To: clientSession(client)}, nil
}

// SwitchBack switches the terminals SwitchAway moved to the session name,
// the task key's, again: its undo, which it checks as. Only a terminal
// still showing the session it was moved to goes back: one you have
// moved since, or closed, is left. One it can't switch is in its error.
func SwitchBack(ctx context.Context, key qid.Qid, moved []Moved, name string) error {
	if err := check.Check(ctx, "session", "stop", check.Facts{Task: string(key)}); err != nil {
		return err
	}
	var failed []error
	for _, m := range moved {
		if m.To == "" || clientSession(m.Client) != m.To {
			continue
		}
		failed = append(failed, tmux.SwitchClient(m.Client, tmux.SessionTarget(name)))
	}
	return errors.Join(failed...)
}

// clientSession is the session the terminal client shows: "" for a
// client tmux doesn't have, or when tmux can't say.
func clientSession(client string) string {
	out, err := tmux.ListClients("", "#{client_name}\t#{client_session}")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		if name, s, _ := strings.Cut(line, "\t"); name == client {
			return s
		}
	}
	return ""
}

// SwitchAwayAndStop switches every terminal showing the session name, the
// task key's, away (SwitchAway), then stops the session (Stop), and gives
// the terminals it moved. A terminal with no other session to go to
// stays, and is detached. A refusal is its error before any terminal
// moves. When the session won't stop, it switches the terminals back
// (SwitchBack) before it fails: a step that fails has no output to tell
// its undo which they were.
func SwitchAwayAndStop(ctx context.Context, key qid.Qid, name string) ([]Moved, error) {
	return switchAwayAndStop(ctx, key, name, Stop)
}

// switchAwayAndStop is SwitchAwayAndStop, stopping with stopIt.
func switchAwayAndStop(ctx context.Context, key qid.Qid, name string, stopIt func(context.Context, qid.Qid) error) ([]Moved, error) {
	if err := check.Check(ctx, "session", "stop", check.Facts{Task: string(key)}); err != nil {
		return nil, err
	}
	var moved []Moved
	for _, cl := range ClientsOn(name) {
		m, err := SwitchAway(ctx, key, cl)
		if errs.CodeOf(err) == errs.RefusedForAgent || errors.Is(err, check.ErrNoCaller) {
			return nil, err
		}
		if err == nil {
			moved = append(moved, m)
		}
	}
	if err := stopIt(ctx, key); err != nil {
		if back := SwitchBack(ctx, key, moved, name); back != nil {
			err = fmt.Errorf("%w; switching the terminals back to %s: %v", err, name, back)
		}
		return nil, err
	}
	return moved, nil
}

// Caller is where a command's caller runs in tmux: its pane's session and
// window. Empty outside tmux, in a pane of another tmux server than
// wisp's, or when tmux can't say.
type Caller struct{ Session, Window string }

// CallerOf is the caller's pane, from ctx's environment, the caller's
// (stdio.Env): its TMUX_PANE, when its TMUX names the server wisp's tmux
// talks to. Pane ids repeat across servers (tmux -L, a nested tmux), so
// the pane is asked for its server's socket too, which must be the first
// field of TMUX. A read: it checks nothing.
func CallerOf(ctx context.Context) Caller {
	id := stdio.Getenv(ctx, "TMUX_PANE")
	socket, _, _ := strings.Cut(stdio.Getenv(ctx, "TMUX"), ",")
	if id == "" || socket == "" {
		return Caller{}
	}
	out, err := tmux.DisplayMessage(id, "#{socket_path}\t#{session_name}\t#{window_name}")
	if err != nil {
		return Caller{}
	}
	parts := strings.SplitN(strings.TrimRight(out, "\n"), "\t", 3)
	if len(parts) != 3 || parts[0] != socket {
		return Caller{}
	}
	return Caller{Session: parts[1], Window: parts[2]}
}

// IsRepoWindow reports whether a task session's window belongs to a repo:
// its name is repo:window, such as backend:server.
func IsRepoWindow(window, repo string) bool {
	return strings.HasPrefix(window, repo+":")
}

// IsRunning is a probe of whether the task key's session runs: Happened
// when one tagged with key does (Tagged). When none does, a session named
// name may be wisp's, made before it was tagged, or someone else's:
// Unknown. NotHappened when neither runs, and Unknown when tmux can't say.
func IsRunning(key qid.Qid, name string) probe.Outcome {
	running, err := Running()
	if err != nil {
		return probe.Unknown
	}
	if Tagged(key) != "" {
		return probe.Happened
	}
	if _, ok := running[name]; ok {
		return probe.Unknown
	}
	return probe.NotHappened
}
