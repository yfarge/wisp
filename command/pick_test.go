package command

import (
	"errors"
	"io"
	"os"
	"path/filepath"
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
	if got, want := removeArgs(taskItem()), []string{"remove", "--allow-unpushed", "--task", "ENG-1"}; !slices.Equal(got, want) {
		t.Errorf("task: %q, want %q", got, want)
	}
	lone := &pick.Item{Key: "backend/feat", Repos: []pick.Repo{{Workspace: taskMembers()[0]}}}
	lone.Repos[0].Workspace.InTask = false
	if got, want := removeArgs(lone), []string{"remove", "--allow-unpushed", "backend/feat"}; !slices.Equal(got, want) {
		t.Errorf("lone workspace: %q, want %q", got, want)
	}
}

func TestThePickerRerunsSetupForTheReposThatNeedIt(t *testing.T) {
	frontendOnly := func(w *workspace.Workspace) bool { return w.RepoName == "frontend" }
	if got, want := setupNames(taskItem(), frontendOnly), []string{"frontend/ENG-1"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	none := func(*workspace.Workspace) bool { return false }
	if got, want := setupNames(taskItem(), none), []string{"backend/ENG-1", "frontend/ENG-1"}; !slices.Equal(got, want) {
		t.Errorf("with none needing it: %q, want every repo, %q", got, want)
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
	s.tmux("switch-client", "-c", client, "-t", "=keep")
	o := openPicker(s, client, "A")    // keep before it
	s.tmux("kill-session", "-t", "=A") // removed or archived in the picker

	if err := switchFrom(o, "B", "B"); err != nil {
		t.Fatal(err)
	}
	session, last := clientState(s, client)
	if session != "B" {
		t.Errorf("client is on %s, want B", session)
	}
	if last != "keep" {
		t.Errorf("went via %s, want keep, the one before A (A2 would be taking it for A)", last)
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
	state := func() pick.SetupState {
		a := &pickActions{st: st, cache: map[string]setupCache{}}
		return a.setupState(w)
	}
	failed := func() bool { return state().Failed }

	id, err := setup.Begin(st, w)
	if err != nil {
		t.Fatal(err)
	}
	s.tmux("new-window", "-d", "-t", "="+w.SessionName()+":", "-n", setupWindow)
	if failed() || !state().Running {
		t.Errorf("a setup still running in its window: %+v, want running", state())
	}
	s.tmux("kill-window", "-t", "="+w.SessionName()+":"+setupWindow)
	if !failed() {
		t.Error("a setup whose window went without finishing doesn't count as failed")
	}
	// wisp setup on a workspace with no session runs in a terminal, with
	// no window, holding the setup lock.
	release, err := setup.Lock(st, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if failed() || !state().Running {
		t.Errorf("a setup running in a terminal: %+v, want running", state())
	}
	release()
	if _, err := setup.Execute(st, id, []string{"exit 3"}, hook.Env{}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !failed() {
		t.Error("a failed setup doesn't count as failed")
	}
}

// wisp remove doesn't ask git about a worktree that's gone, and nor does
// the picker.
func TestThePickerCanRemoveAWorkspaceWhoseWorktreeIsGone(t *testing.T) {
	gone := taskMembers()[0]
	gone.WorktreePath = filepath.Join(t.TempDir(), "gone")
	it := &pick.Item{Key: "backend/gone", Repos: []pick.Repo{{Workspace: gone}}}
	if _, _, err := (&pickActions{}).Unsaved(it); err != nil {
		t.Errorf("Unsaved: %v", err)
	}
}

func TestEnterAfterRemovingTheSessionYouCameFromPassesThroughTheOneBefore(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A") // B before it
	s.tmux("kill-session", "-t", "=A")

	if err := switchFrom(o, "A2", "A2"); err != nil {
		t.Fatal(err)
	}
	if session, last := clientState(s, client); session != "A2" || last != "B" {
		t.Errorf("client on %s, last %s; want A2, last B (never the picker)", session, last)
	}
}

func TestEnterOnAPaneThatClosedStaysInThePicker(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A")
	pane := s.tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=A2:")
	s.tmux("kill-pane", "-t", pane)

	if err := switchFrom(o, pane, "A2"); err == nil {
		t.Error("no error for a pane that's gone")
	}
	if session, _ := clientState(s, client); session != pickSession {
		t.Errorf("client is on %s, want the picker, which shows the error", session)
	}
}

// A client that came to the picker without prefix + s (tmux attach after
// the one that opened it detached) still leaves it.
func TestEnterWorksForAClientThatAttachedToThePicker(t *testing.T) {
	s, first := pickerSandbox(t)
	o := openPicker(s, first, "A")
	s.tmux("detach-client", "-t", first)
	s.waitFor("the first client gone", func() bool {
		out, _ := s.try(s.home, "tmux", "-L", s.sock, "list-clients")
		return out == ""
	})
	s.attach(pickSession)
	second := s.tmux("list-clients", "-F", "#{client_name}")
	if second == first {
		o.client = "/dev/ttys-gone" // the new terminal got another tty
	}

	if err := switchFrom(o, "B", "B"); err != nil {
		t.Fatal(err)
	}
	if session, _ := clientState(s, second); session != "B" {
		t.Errorf("client is on %s, want B", session)
	}
}

// c with the name of an existing task adds the repo to that task (wisp add
// joins it), so the picker goes to the task's session, not repo/name.
func TestCreateGoesToTheSessionTheWorkspaceJoined(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, repo := range []string{"backend", "tools"} {
		w := &workspace.Workspace{Name: "ENG-1", Repo: "github.com/acme/" + repo, RepoName: repo, WorktreePath: "/wt/ENG-1/" + repo}
		if err := workspace.CreateInTask(st, w, "/wt/ENG-1"); err != nil {
			t.Fatal(err)
		}
	}
	lone := &workspace.Workspace{Name: "feat", Repo: "github.com/acme/tools", RepoName: "tools", WorktreePath: "/wt/tools/feat"}
	if err := workspace.Create(st, lone); err != nil {
		t.Fatal(err)
	}

	if got := createdSession(st, "tools", "ENG-1"); got != "ENG-1" {
		t.Errorf("joined a task: session %q, want ENG-1", got)
	}
	if got := createdSession(st, "tools", "feat"); got != "tools/feat" {
		t.Errorf("a lone workspace: session %q, want tools/feat", got)
	}
}

// wisp db restore moves the database aside and writes a new file; the
// always-open picker notices and restarts, instead of reading the old one.
func TestThePickerNoticesTheDatabaseWasReplaced(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "wisp.db")
	if err := os.WriteFile(db, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	opened, err := os.Stat(db)
	if err != nil {
		t.Fatal(err)
	}
	if replacedSince(db, opened) {
		t.Error("the same file counts as replaced")
	}
	if err := os.Rename(db, db+".replaced"); err != nil {
		t.Fatal(err)
	}
	if replacedSince(db, opened) {
		t.Error("a database moved aside, with none in its place yet, counts as replaced")
	}
	if err := os.WriteFile(db, []byte("restored"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !replacedSince(db, opened) {
		t.Error("a restored database doesn't count as replaced")
	}
}

// The picker's x refuses commits on a detached HEAD before asking, since
// no branch keeps them once the worktree goes.
func TestThePickerRefusesToRemoveCommitsOnADetachedHead(t *testing.T) {
	s := newSandbox(t, "")
	clone := s.repo("backend")
	s.run(clone, "git", "checkout", "-q", "--detach")
	s.run(clone, "git", "commit", "-q", "--allow-empty", "-m", "on no branch")
	w := &workspace.Workspace{Name: "feat", RepoName: "backend", WorktreePath: clone}
	it := &pick.Item{Key: "backend/feat", Repos: []pick.Repo{{Workspace: w}}}

	_, _, err := (&pickActions{}).Unsaved(it)
	var why pick.Refusal
	if !errors.As(err, &why) || !strings.Contains(string(why), "detached") {
		t.Errorf("Unsaved: %v, want a refusal for the detached HEAD", err)
	}
}

// recordOpener sets what prefix + s records.
func recordOpener(s *sandbox, o opener) {
	s.tmux("set-option", "-g", "@ws_pick_client", o.client)
	s.tmux("set-option", "-g", "@ws_pick_prev", o.prev)
	s.tmux("set-option", "-g", "@ws_pick_last", o.last)
}

// With the session you came from and the one before it both gone, Enter
// passes through another session, so prefix + L never lands on the picker.
func TestEnterWithBothSessionsBeforeGoneStillKeepsThePickerOutOfLast(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A") // B before it
	s.tmux("kill-session", "-t", "=A")
	s.tmux("kill-session", "-t", "=B")

	if err := switchFrom(o, "A2", "A2"); err != nil {
		t.Fatal(err)
	}
	if session, last := clientState(s, client); session != "A2" || last == pickSession {
		t.Errorf("client on %s, last %s; want A2, and never the picker as last", session, last)
	}
}

// Esc with the session you came from and the one before it both gone
// goes to another session, and says so when there's none.
func TestEscWithBothSessionsBeforeGoneGoesToAnother(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "A") // B before it
	recordOpener(s, o)
	s.tmux("kill-session", "-t", "=A")
	s.tmux("kill-session", "-t", "=B")

	if err := (&pickActions{serve: true}).Leave(); err != nil {
		t.Fatal(err)
	}
	if session, _ := clientState(s, client); session == pickSession {
		t.Error("Esc left the client in the picker")
	}

	s.tmux("switch-client", "-c", client, "-t", "="+pickSession)
	s.tmux("kill-session", "-t", "=A2")
	s.tmux("kill-session", "-t", "=keep")
	if err := (&pickActions{serve: true}).Leave(); err == nil {
		t.Error("Esc with no other session: no error to show")
	}
}

// wisp jump (prefix + N) pressed while you're on the picker leaves it the
// way Enter does, so prefix + L goes back to where you opened the picker
// from, never to the picker.
func TestJumpFromThePickerKeepsThePickerOutOfLast(t *testing.T) {
	s, client := pickerSandbox(t)
	o := openPicker(s, client, "B")
	// What prefix + s records.
	s.tmux("set-option", "-g", "@ws_pick_client", o.client)
	s.tmux("set-option", "-g", "@ws_pick_prev", o.prev)
	s.tmux("set-option", "-g", "@ws_pick_last", o.last)
	pane := s.tmux("display-message", "-p", "-t", "=A:", "#{pane_id}")

	if err := goToPane(pane); err != nil {
		t.Fatal(err)
	}
	if session, last := clientState(s, client); session != "A" || last != "B" {
		t.Errorf("client on %s, last %s; want A, last B (never the picker)", session, last)
	}
}

// Off the picker, jump is a plain switch.
func TestJumpElsewhereSwitchesToThePane(t *testing.T) {
	s, client := pickerSandbox(t) // the client is on B
	pane := s.tmux("display-message", "-p", "-t", "=A:", "#{pane_id}")

	if err := goToPane(pane); err != nil {
		t.Fatal(err)
	}
	if session, last := clientState(s, client); session != "A" || last != "B" {
		t.Errorf("client on %s, last %s; want A, last B", session, last)
	}
}
