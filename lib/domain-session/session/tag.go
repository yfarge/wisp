package session

import (
	"wisp/lib/common/qid"
	"wisp/lib/gateway/sqlite"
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
