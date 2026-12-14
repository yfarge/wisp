package session

import (
	"fmt"

	"wisp/lib/common/qid"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Tag is the tmux session option that holds a session's id, its task's.
const Tag = "@ws_session"

// ResolveTag is the id of the session a tmux session's @ws_session tag
// names, read without changing tmux: a qid is itself, and a display id,
// which a tag set before migration 16 holds, is the session whose id has
// it. "" for no tag, or a display id no session has.
func ResolveTag(q sqlite.Tx, tag string) (qid.Qid, error) {
	if tag == "" {
		return "", nil
	}
	if id, err := qid.Parse(tag); err == nil {
		return id, nil
	}
	all, err := AllIn(q)
	if err != nil {
		return "", err
	}
	for _, s := range all {
		if s.ID.DisplayID() == tag {
			return s.ID, nil
		}
	}
	return "", nil
}

// TagOf reads the tmux session name's @ws_session as tmux has it: "" when
// unset, a display id when set before migration 16.
func TagOf(name string) string { return tmux.SessionOption(name, Tag) }

// TagNames reports whether a session tag names the task key: its qid, or
// the display id a tag set before migration 16 holds.
func TagNames(tag string, key qid.Qid) bool {
	return tag != "" && (tag == string(key) || tag == key.DisplayID())
}

// RunningOf is the name of the task key's running session, "" when none
// runs: the one tagged with key (Tagged), else the one called name, the
// task's, unless it is tagged with another task.
func RunningOf(key qid.Qid, name string) string {
	if s := Tagged(key); s != "" {
		return s
	}
	if tmux.SessionExists(name) {
		if tag := TagOf(name); tag == "" || TagNames(tag, key) {
			return name
		}
	}
	return ""
}

// TagIfUntagged tags the session name, the task key's found by its name
// (RunningOf), with key when no running session is tagged with it: one
// made before sessions were tagged. wisp archive and wisp migrate stop
// only the tagged session (Stop), so they tag it first. It checks
// nothing: its caller has checked the stop it tags for.
func TagIfUntagged(name string, key qid.Qid) error {
	if Tagged(key) != "" {
		return nil
	}
	if err := tmux.SetSessionOption(name, Tag, string(key)); err != nil {
		return fmt.Errorf("tagging the session %s with its task's id: %w", name, err)
	}
	return nil
}

// AnotherRuns reports whether a session other than name runs, for a
// terminal on name to switch to. When tmux can't say, it reports true:
// the switch then says what's wrong.
func AnotherRuns(name string) bool {
	running, err := Running()
	if err != nil {
		return true
	}
	for s := range running {
		if s != name {
			return true
		}
	}
	return false
}
