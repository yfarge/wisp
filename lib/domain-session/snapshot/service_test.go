package snapshot

import (
	"context"
	"errors"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-policy/check"
)

// MoveDirsIn is MoveDirs for wisp migrate and wisp rename, checking
// task/<why> on the session's task first: with no caller, or as an agent
// the key refuses, it moves nothing.
func TestMoveDirsInChecksItsWhy(t *testing.T) {
	st, id := setup(t)
	if _, err := Save(st, id, Snapshot{Windows: []Window{{Name: "w", Panes: []Pane{{ID: qidtest.ID[qid.Pane](1), Dir: "/old"}}}}}); err != nil {
		t.Fatal(err)
	}
	move := func(string, bool) string { return "/new" }
	agent := actor.With(context.Background(), actor.Actor{Kind: actor.Agent, TaskID: string(id), Scope: actor.Scope{Tasks: []string{string(id)}}})
	if _, err := MoveDirsIn(context.Background(), st.DB, check.Migrate, id, move, nil, nil); !errors.Is(err, check.ErrNoCaller) {
		t.Errorf("with no caller = %v, want ErrNoCaller", err)
	}
	const refused = "agents can't migrate tasks: it moves every task's folders; ask the user"
	if _, err := MoveDirsIn(agent, st.DB, check.Migrate, id, move, nil, nil); err == nil || err.Error() != refused {
		t.Errorf("as an agent = %v, want %q", err, refused)
	}
	if got, _ := Get(st, id); got.Windows[0].Panes[0].Dir != "/old" {
		t.Fatalf("a refused move moved the pane to %s", got.Windows[0].Panes[0].Dir)
	}
	user := actor.With(context.Background(), actor.Actor{Kind: actor.User})
	if _, err := MoveDirsIn(user, st.DB, check.Migrate, id, move, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, id); got.Windows[0].Panes[0].Dir != "/new" {
		t.Errorf("the pane is in %s, want /new", got.Windows[0].Panes[0].Dir)
	}
}
