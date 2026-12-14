package taskwatch

import (
	"bytes"
	"encoding/json"
	"slices"

	"wisp/lib/wire"
)

// diff is what changed from was to now: the rows that are new or whose
// JSON differs, keyed by ID; the ids no longer there; every id in now's
// order; and Config and Error when either changed. It is nil only when
// the rows, the order, Config and Error are all as they were.
func diff(was, now State) *wire.WatchChange {
	before := make(map[string][]byte, len(was.Tasks))
	var wasOrder []string
	for _, t := range was.Tasks {
		before[t.ID] = rowJSON(t)
		wasOrder = append(wasOrder, t.ID)
	}

	c := &wire.WatchChange{Order: make([]string, 0, len(now.Tasks))}
	there := make(map[string]bool, len(now.Tasks))
	for _, t := range now.Tasks {
		c.Order = append(c.Order, t.ID)
		there[t.ID] = true
		if b, ok := before[t.ID]; !ok || b == nil || !bytes.Equal(b, rowJSON(t)) {
			c.Tasks = append(c.Tasks, t)
		}
	}
	for _, t := range was.Tasks {
		if !there[t.ID] {
			c.Gone = append(c.Gone, t.ID)
		}
	}
	if was.Config != now.Config {
		c.Config = &now.Config
	}
	if was.Error != now.Error {
		c.Error = &now.Error
	}

	if len(c.Tasks) == 0 && len(c.Gone) == 0 && c.Config == nil && c.Error == nil && slices.Equal(c.Order, wasOrder) {
		return nil
	}
	return c
}

// rowJSON is t as the watch sends it; nil when it doesn't encode, so the
// row counts as changed.
func rowJSON(t wire.Task) []byte {
	b, err := json.Marshal(t)
	if err != nil {
		return nil
	}
	return b
}
