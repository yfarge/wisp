package session

import (
	"context"
	"errors"
	"slices"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/tmux"
	"wisp/lib/gateway/tmux/tmuxtest"
)

var (
	worktree1 = qid.Qid(qidtest.ID[qid.Worktree](1))

	asUser = actor.With(context.Background(), actor.Actor{Kind: actor.User})
	// asAgentOfT1 is task1's agent, whose scope is task1 alone.
	asAgentOfT1 = actor.With(context.Background(), actor.Actor{Kind: actor.Agent, TaskID: string(task1),
		Scope: actor.Scope{Tasks: []string{string(task1)}}})
)

// windowNames lists a running session's window names, in order.
func windowNames(t *testing.T, name string) []string {
	t.Helper()
	running, err := Running()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, w := range running[name] {
		names = append(names, w.Name)
	}
	return names
}

// taskSession starts a session called name with an agent window and two
// windows each of backend and frontend.
func taskSession(t *testing.T, name string) {
	t.Helper()
	newSession(t, name, "agent")
	for _, w := range []string{"backend:terminal", "frontend:terminal", "backend:server", "frontend:server"} {
		if _, err := tmux.NewWindow(name, w, t.TempDir(), "#{window_id}"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEveryServiceRefusesWithoutACaller(t *testing.T) {
	sandboxServer(t)
	st := testStore(t)
	if _, err := Create(st.DB, task2, "kept"); err != nil {
		t.Fatal(err)
	}
	taskSession(t, "cache-tab")
	windows := windowNames(t, "cache-tab")
	for _, c := range []struct {
		name string
		call func(context.Context) error
	}{
		{"CreateRecord", func(ctx context.Context) error { return CreateRecord(ctx, st.DB, task1, "cache-tab") }},
		{"DeleteRecord", func(ctx context.Context) error { return DeleteRecord(ctx, st.DB, task2) }},
		{"Stop", func(ctx context.Context) error { return Stop(ctx, task1) }},
		{"CloseRepoWindows", func(ctx context.Context) error {
			return CloseRepoWindows(ctx, task1, worktree1, "", "cache-tab", "backend")
		}},
		{"SwitchAway", func(ctx context.Context) error { _, err := SwitchAway(ctx, task1, "/dev/ttys999"); return err }},
		{"SwitchBack", func(ctx context.Context) error {
			return SwitchBack(ctx, task1, []Moved{{Client: "/dev/ttys999", To: "B"}}, "cache-tab")
		}},
	} {
		if err := c.call(context.Background()); !errors.Is(err, check.ErrNoCaller) {
			t.Errorf("%s with no caller = %v, want ErrNoCaller", c.name, err)
		}
	}
	if all, err := All(st); err != nil || len(all) != 1 || all[0].ID != task2 {
		t.Errorf("sessions = %+v, %v; want task2's alone, as it was", all, err)
	}
	if got := windowNames(t, "cache-tab"); !slices.Equal(got, windows) {
		t.Errorf("cache-tab's windows = %q, want %q, as they were", got, windows)
	}
}

// Each service checks its key as the caller in the context: an agent may
// not stop its own task's session, delete its record, or close windows
// in a task outside its scope.
func TestTheServicesCheckTheirKeys(t *testing.T) {
	sandboxServer(t)
	st := testStore(t)
	if _, err := Create(st.DB, task1, "cache-tab"); err != nil {
		t.Fatal(err)
	}
	taskSession(t, "cache-tab")
	for _, c := range []struct {
		name, want string
		call       func(context.Context) error
	}{
		{"Stop", "agents can't stop that task's session: it stops every agent in the task; ask the user",
			func(ctx context.Context) error { return Stop(ctx, task1) }},
		{"DeleteRecord", "agents can't remove a whole task, or its last worktree: it deletes the task its agents work in; ask the user",
			func(ctx context.Context) error { return DeleteRecord(ctx, st.DB, task1) }},
		{"CloseRepoWindows", "agents can't remove that worktree: it's outside their task and its sub tasks; ask the user",
			func(ctx context.Context) error {
				return CloseRepoWindows(ctx, task2, worktree1, string(task1), "cache-tab", "backend")
			}},
		{"SwitchAway", "agents can't stop that task's session: it stops every agent in the task; ask the user",
			func(ctx context.Context) error { _, err := SwitchAway(ctx, task1, "/dev/ttys999"); return err }},
		{"SwitchBack", "agents can't stop that task's session: it stops every agent in the task; ask the user",
			func(ctx context.Context) error {
				return SwitchBack(ctx, task1, []Moved{{Client: "/dev/ttys999", To: "B"}}, "cache-tab")
			}},
	} {
		if err := c.call(asAgentOfT1); err == nil || err.Error() != c.want {
			t.Errorf("%s as task1's agent = %v, want %q", c.name, err, c.want)
		}
	}
	if s, err := Get(st, task1); err != nil || s.ID != task1 || !tmux.SessionExists("cache-tab") || len(windowNames(t, "cache-tab")) != 5 {
		t.Errorf("a refused service changed something: session %+v (%v), running %v", s, err, tmux.SessionExists("cache-tab"))
	}
	// Nor of one in its own task that its task's agents didn't add.
	const notAdded = "agents can't remove that worktree: their task's agents didn't add it; ask the user"
	if err := CloseRepoWindows(asAgentOfT1, task1, worktree1, "", "cache-tab", "backend"); err == nil || err.Error() != notAdded {
		t.Errorf("CloseRepoWindows of a worktree the user added = %v, want %q", err, notAdded)
	}
	if len(windowNames(t, "cache-tab")) != 5 {
		t.Error("a refused CloseRepoWindows closed windows")
	}
	// It may close windows of a worktree its task added, in its own task.
	if err := CloseRepoWindows(asAgentOfT1, task1, worktree1, string(task1), "cache-tab", "backend"); err != nil {
		t.Errorf("CloseRepoWindows in its own task = %v, want nil", err)
	}
}

func TestCreateAndDeleteRecord(t *testing.T) {
	st := testStore(t)
	if err := CreateRecord(asUser, st.DB, task1, "cache-tab"); err != nil {
		t.Fatal(err)
	}
	if s, err := Get(st, task1); err != nil || s != (Session{ID: task1, Key: task1, Name: "cache-tab"}) {
		t.Errorf("Get after CreateRecord = %+v, %v", s, err)
	}
	for range 2 { // deleting one already gone is done
		if err := DeleteRecord(asUser, st.DB, task1); err != nil {
			t.Fatal(err)
		}
	}
	if s, err := Get(st, task1); err != nil || s != (Session{}) {
		t.Errorf("Get after DeleteRecord = %+v, %v; want none", s, err)
	}
}

// RenameIn records the session's new tmux name for wisp migrate and wisp
// rename, checking task/<why> on its task first.
func TestRenameInChecksItsWhy(t *testing.T) {
	st := testStore(t)
	if err := CreateRecord(asUser, st.DB, task1, "backend/feat"); err != nil {
		t.Fatal(err)
	}
	if err := RenameIn(context.Background(), st.DB, check.Migrate, task1, "feat"); !errors.Is(err, check.ErrNoCaller) {
		t.Errorf("with no caller = %v, want ErrNoCaller", err)
	}
	const refused = "agents can't migrate tasks: it moves every task's folders; ask the user"
	if err := RenameIn(asAgentOfT1, st.DB, check.Migrate, task1, "feat"); err == nil || err.Error() != refused {
		t.Errorf("as task1's agent = %v, want %q", err, refused)
	}
	if s, _ := Get(st, task1); s.Name != "backend/feat" {
		t.Fatalf("a refused rename named the session %s", s.Name)
	}
	if err := RenameIn(asUser, st.DB, check.Migrate, task1, "feat"); err != nil {
		t.Fatal(err)
	}
	if s, _ := Get(st, task1); s.Name != "feat" {
		t.Errorf("the session is named %s, want feat", s.Name)
	}
}

// Stop ends the session tagged with its task, under whatever name it has
// now, and no other: not one that only has the task's name, which wisp
// can't tell is its own.
func TestStopEndsTheTaggedSession(t *testing.T) {
	sandboxServer(t)
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "renamed", Window: "agent", Dir: t.TempDir(),
		Format: "#{window_id}", ID: string(task1)}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tmux.KillSession("renamed") }) // when Stop didn't
	// cache-tab has task1's name but no tag; it keeps the server up.
	newSession(t, "cache-tab", "x")
	if got := Tagged(task1); got != "renamed" {
		t.Errorf("Tagged = %q, want renamed", got)
	}
	if got := IsRunning(task1, "cache-tab"); got != probe.Happened {
		t.Errorf("IsRunning before Stop = %s, want happened", got)
	}
	if err := Stop(asUser, task1); err != nil {
		t.Fatal(err)
	}
	if tmux.SessionExists("renamed") || !tmux.SessionExists("cache-tab") {
		t.Errorf("after Stop: renamed running %v, cache-tab running %v; want only cache-tab", tmux.SessionExists("renamed"), tmux.SessionExists("cache-tab"))
	}
	// A session of the task's name that isn't tagged may be wisp's or
	// not: unknown.
	if got := IsRunning(task1, "cache-tab"); got != probe.Unknown {
		t.Errorf("IsRunning with only an untagged cache-tab = %s, want unknown", got)
	}
	if got := IsRunning(task1, "wrap-lines"); got != probe.NotHappened {
		t.Errorf("IsRunning with no session of either = %s, want not happened", got)
	}
	if err := Stop(asUser, task1); err != nil {
		t.Errorf("Stop with no tagged session = %v, want nil", err)
	}
	if !tmux.SessionExists("cache-tab") {
		t.Error("Stop ended a session that only has the task's name")
	}
}

func TestIsRunningWithNoServer(t *testing.T) {
	if got := IsRunning(task1, "cache-tab"); got != probe.NotHappened {
		t.Errorf("IsRunning with no server = %s, want not happened", got)
	}
	if got := Tagged(task1); got != "" {
		t.Errorf("Tagged with no server = %q, want none", got)
	}
}

func TestCloseRepoWindowsClosesOnlyThatRepos(t *testing.T) {
	sandboxServer(t)
	taskSession(t, "cache-tab")
	if err := CloseRepoWindows(asUser, task1, worktree1, "", "cache-tab", "backend"); err != nil {
		t.Fatal(err)
	}
	if got, want := windowNames(t, "cache-tab"), []string{"agent", "frontend:terminal", "frontend:server"}; !slices.Equal(got, want) {
		t.Errorf("windows = %q, want %q", got, want)
	}
	if err := CloseRepoWindows(asUser, task1, worktree1, "", "no-such-session", "backend"); err != nil {
		t.Errorf("CloseRepoWindows in a session not running = %v, want nil", err)
	}
	if err := CloseRepoWindows(asUser, task1, worktree1, "", "", "frontend"); err != nil {
		t.Errorf("CloseRepoWindows with no session named = %v, want nil", err)
	}
	if got, want := windowNames(t, "cache-tab"), []string{"agent", "frontend:terminal", "frontend:server"}; !slices.Equal(got, want) {
		t.Errorf("after closing in no session, windows = %q, want %q", got, want)
	}
}

// ClientsOn lists the terminals showing a session: none for a session no
// terminal shows, or with no server.
func TestClientsOnASessionNoTerminalShows(t *testing.T) {
	if got := ClientsOn("cache-tab"); got != nil {
		t.Errorf("ClientsOn with no server = %q, want none", got)
	}
	sandboxServer(t)
	newSession(t, "cache-tab", "agent")
	if got := ClientsOn("cache-tab"); got != nil {
		t.Errorf("ClientsOn = %q, want none", got)
	}
}

// SwitchAway moves each terminal off the task's session and says where
// to; SwitchBack brings back those still there, and leaves one you have
// moved since where you put it.
func TestSwitchBackLeavesATerminalYouMovedSince(t *testing.T) {
	sandboxServer(t)
	newSession(t, "B", "w")
	newSession(t, "C", "w")
	newSession(t, "cache-tab", "agent")
	first, second := tmuxtest.Attach(t, "cache-tab"), tmuxtest.Attach(t, "cache-tab")
	var moved []Moved
	for _, c := range []string{first, second} {
		m, err := SwitchAway(asUser, task1, c)
		if err != nil {
			t.Fatal(err)
		}
		if m.Client != c || m.To == "" || m.To == "cache-tab" || clientSession(c) != m.To {
			t.Fatalf("SwitchAway(%s) = %+v, the terminal on %s", c, m, clientSession(c))
		}
		moved = append(moved, m)
	}
	if err := tmux.SwitchClient(second, tmux.SessionTarget("C")); err != nil {
		t.Fatal(err)
	}
	if moved[1].To == "C" {
		if err := tmux.SwitchClient(second, tmux.SessionTarget("B")); err != nil {
			t.Fatal(err)
		}
	}
	elsewhere := clientSession(second)
	if err := SwitchBack(asUser, task1, moved, "cache-tab"); err != nil {
		t.Fatal(err)
	}
	if got := clientSession(first); got != "cache-tab" {
		t.Errorf("the terminal left where SwitchAway put it is on %s, want cache-tab", got)
	}
	if got := clientSession(second); got != elsewhere {
		t.Errorf("the terminal you moved to %s is on %s, want it left there", elsewhere, got)
	}
}

// SwitchAwayAndStop switches each terminal off the session before it stops
// it, and says where each went; when the session won't stop, it switches
// them back before it fails (moved from wisp remove's stop).
func TestSwitchAwayAndStopSwitchesBackWhenTheSessionWontStop(t *testing.T) {
	sandboxServer(t)
	t.Cleanup(func() { _ = tmux.KillServer() })
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "X", Window: "agent", Dir: t.TempDir(),
		Format: "#{window_id}", ID: string(task1)}); err != nil {
		t.Fatal(err)
	}
	newSession(t, "other", "w")
	client := tmuxtest.Attach(t, "X")
	wontStop := func(context.Context, qid.Qid) error { return errors.New("lost server") }
	if moved, err := switchAwayAndStop(asUser, task1, "X", wontStop); err == nil || moved != nil {
		t.Fatalf("switchAwayAndStop with a stop that fails = %+v, %v; want its error", moved, err)
	}
	if got := tmuxtest.Showing(client); got != "X" {
		t.Errorf("after a stop that failed, the terminal shows %q, want X again", got)
	}
	moved, err := SwitchAwayAndStop(asUser, task1, "X")
	if err != nil || len(moved) != 1 || moved[0].Client != client || moved[0].To != "other" {
		t.Fatalf("SwitchAwayAndStop = %+v, %v; want the terminal moved to other", moved, err)
	}
	if got := tmuxtest.Showing(client); got != "other" || tmux.SessionExists("X") {
		t.Errorf("after the stop, the terminal shows %q and X runs %v; want other, and X gone", got, tmux.SessionExists("X"))
	}
	// Refused, it moves no terminal and stops nothing.
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "Y", Window: "agent", Dir: t.TempDir(),
		Format: "#{window_id}", ID: string(task2)}); err != nil {
		t.Fatal(err)
	}
	if err := tmux.SwitchClient(client, tmux.SessionTarget("Y")); err != nil {
		t.Fatal(err)
	}
	if _, err := SwitchAwayAndStop(asAgentOfT1, task2, "Y"); errs.CodeOf(err) != errs.RefusedForAgent {
		t.Errorf("SwitchAwayAndStop of another task's session as an agent = %v, want refused", err)
	}
	if got := tmuxtest.Showing(client); got != "Y" || !tmux.SessionExists("Y") {
		t.Errorf("after a refusal the terminal shows %q and Y runs %v; want Y, running", got, tmux.SessionExists("Y"))
	}
}
