package pane

import (
	"wisp/lib/common/qid"
	"wisp/lib/gateway/sqlite"
)

// ResolveTag is the id of the pane a tmux pane's @ws_pane tag names, read
// without changing tmux: a qid is itself, and a display id, which a tag
// set before migration 16 holds, is looked up. "" for no tag, or a display
// id no row has. The CLI re-tags a pane whose tag names no row; wispd reads
// it as no pane.
func ResolveTag(q sqlite.Tx, tag string) (ID, error) {
	if tag == "" {
		return "", nil
	}
	if id, err := qid.ParseOf[qid.Pane](tag); err == nil {
		return id, nil
	}
	return ByDisplayID(q, tag)
}
