package command

import (
	"io"
	"slices"
	"strings"
	"testing"

	"wisp/hook"
	"wisp/pick"
	"wisp/setup"
	"wisp/store"
	"wisp/workspace"
)

func taskItem() *pick.Item {
	it := &pick.Item{Key: "ENG-1"}
	for _, w := range taskMembers() {
		it.Repos = append(it.Repos, pick.Repo{Workspace: w})
	}
	return it
}

func TestThePickerRemovesATaskWhole(t *testing.T) {
	if got, want := removeArgs(taskItem()), []string{"remove", "--force", "--task", "ENG-1"}; !slices.Equal(got, want) {
		t.Errorf("task: %q, want %q", got, want)
	}
	lone := &pick.Item{Key: "backend/feat", Repos: []pick.Repo{{Workspace: taskMembers()[0]}}}
	lone.Repos[0].Workspace.InTask = false
	if got, want := removeArgs(lone), []string{"remove", "--force", "backend/feat"}; !slices.Equal(got, want) {
		t.Errorf("lone workspace: %q, want %q", got, want)
	}
}

func TestThePickerRerunsSetupForEachRepoOfATask(t *testing.T) {
	if got, want := setupNames(taskItem()), []string{"backend/ENG-1", "frontend/ENG-1"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

// pickerSandbox has sessions A, A2 and B and the picker, _wisp, with a
// client attached to B. It returns the client's name.
func pickerSandbox(t *testing.T) (*sandbox, string) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	for _, name := range []string{"A", "A2", "B", pickSession} {
		s.tmux("new-session", "-d", "-s", name)
	}
	s.attach("B")
	return s, s.tmux("list-clients", "-F", "#{client_name}")
}

func clientState(s *sandbox, client string) (session, last string) {
	out := s.tmux("display-message", "-p", "-c", client, "#{client_session}\t#{client_last_session}")
	session, last, _ = strings.Cut(out, "\t")
	return session, last
}

// openPicker does what prefix + s does: from session, it records the
// opener and switches to the picker.
func openPicker(s *sandbox, client, from string) opener {
	s.tmux("switch-client", "-c", client, "-t", "="+from)
	_, last := clientState(s, client)
	s.tmux("switch-client", "-c", client, "-t", "="+pickSession)
	return opener{client: client, prev: from, last: last}
}

func TestEnterStillSwitchesAfterTheSessionYouCameFromIsGone(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A")
	s.tmux("kill-session", "-t", "=A") // removed or archived in the picker

	if err := switchFrom(o, "B", "B"); err != nil {
		t.Fatal(err)
	}
	session, last := clientState(s, client)
	if session != "B" {
		t.Errorf("client is on %s, want B", session)
	}
	if last == "A2" {
		t.Error("went via A2, taking it for A")
	}
}

func TestEnterOnTheSessionYouCameFromKeepsTheOneBefore(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A") // B before it

	if err := switchFrom(o, "A", "A"); err != nil {
		t.Fatal(err)
	}
	if session, last := clientState(s, client); session != "A" || last != "B" {
		t.Errorf("client on %s, last %s; want A, last B (never the picker)", session, last)
	}
}

func TestEscReturnsEvenWhenTheSessionBeforeIsGone(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A")
	s.tmux("kill-session", "-t", "=B")

	if err := switchFrom(o, o.prev, o.prev); err != nil {
		t.Fatal(err)
	}
	if session, _ := clientState(s, client); session != "A" {
		t.Errorf("client is on %s, want A", session)
	}
}

func TestEscAfterRemovingTheSessionYouCameFromGoesToTheOneBefore(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A") // B before it
	s.tmux("kill-session", "-t", "=A")
	// What prefix + s recorded.
	s.tmux("set-option", "-g", "@ws_pick_client", o.client)
	s.tmux("set-option", "-g", "@ws_pick_prev", o.prev)
	s.tmux("set-option", "-g", "@ws_pick_last", o.last)

	(&pickActions{serve: true}).Leave()
	if session, _ := clientState(s, client); session != "B" {
		t.Errorf("client is on %s, want B", session)
	}
}

func TestThePickerSaysSetupFailedOnlyWhenItFailedOrDied(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	st, err := store.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w, err := workspace.Resolve(st, "backend/feat", "")
	if err != nil {
		t.Fatal(err)
	}
	it := &pick.Item{Key: w.SessionName(), Repos: []pick.Repo{{Workspace: w}}}
	failed := func() bool {
		a := &pickActions{st: st, cache: map[string]setupCache{}}
		return a.setupState(it).Failed
	}

	id, err := setup.Begin(st, w)
	if err != nil {
		t.Fatal(err)
	}
	s.tmux("new-window", "-d", "-t", "="+it.Key+":", "-n", setupWindow)
	if failed() {
		t.Error("a setup still running counts as failed")
	}
	s.tmux("kill-window", "-t", "="+it.Key+":"+setupWindow)
	if !failed() {
		t.Error("a setup whose window went without finishing doesn't count as failed")
	}
	if _, err := setup.Execute(st, id, []string{"exit 3"}, hook.Env{}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !failed() {
		t.Error("a failed setup doesn't count as failed")
	}
}
