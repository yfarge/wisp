package event

import (
	"path/filepath"
	"testing"

	"wisp/store"
)

func TestWrappersDelegateToTheEventLog(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	if err := Record(st, Event{Kind: TaskCreated, Task: "feat", Actor: Actor{Kind: User}}); err != nil {
		t.Fatal(err)
	}
	if err := RecordIn(st.DB, Event{Kind: TaskArchived, Task: "feat", Actor: Actor{Kind: Agent}}); err != nil {
		t.Fatal(err)
	}
	got, err := Find(st, "", "feat", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Kind != TaskArchived || got[1].Kind != TaskCreated {
		t.Errorf("events = %+v, want task_archived then task_created", got)
	}
}
