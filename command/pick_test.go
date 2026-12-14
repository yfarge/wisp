package command

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"wisp/config"
	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-orchestration/view"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
	"wisp/pick"
)

// taskItem is task ENG-1 with repos backend and frontend, as Assemble
// makes it.
func taskItem() *view.Item {
	it := &view.Item{Name: "ENG-1", Session: "ENG-1"}
	for _, w := range taskMembers() {
		it.Repos = append(it.Repos, view.RepoRow{Repo: w.RepoName, Address: w.Address(), Path: w.Path})
	}
	return it
}

func TestThePickerRemovesATaskWhole(t *testing.T) {
	if got, want := removeArgs(taskItem()), []string{"remove", "--allow-unpushed", "ENG-1"}; !slices.Equal(got, want) {
		t.Errorf("task: %q, want %q", got, want)
	}
	// A record from the old layout is its own task, named repo/name: remove
	// finds it, and says to migrate it.
	old := &view.Item{Name: "backend/feat", Session: "backend/feat", Repos: []view.RepoRow{{Repo: "backend", OldLayout: true}}}
	if got, want := removeArgs(old), []string{"remove", "--allow-unpushed", "backend/feat"}; !slices.Equal(got, want) {
		t.Errorf("old layout: %q, want %q", got, want)
	}
}

// s reruns setup for the repos whose setup wants it (runs.WantsRerun, in
// RepoRow.Setup.Rerun), or for every repo when none does.
func TestRerunAsksForTheReposThatWantIt(t *testing.T) {
	it := taskItem()
	it.Repos[1].Setup.Rerun = true
	if got, want := setupNames(it), []string{"ENG-1/frontend"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := setupNames(taskItem()), []string{"ENG-1/backend", "ENG-1/frontend"}; !slices.Equal(got, want) {
		t.Errorf("with none wanting it: %q, want every repo, %q", got, want)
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

	if err := (&pickActions{serve: true}).Leave(); err != nil {
		t.Fatal(err)
	}
	if session, _ := clientState(s, client); session != "B" {
		t.Errorf("client is on %s, want B", session)
	}
}

// The picker's setup badges come from RepoRow.Setup, which Gather and
// Assemble make from the run, its window and the setup lock.
func TestThePickerSaysSetupFailedOnlyWhenItFailedOrDied(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w, err := task.ResolveWorktree(st, "backend/feat", "")
	if err != nil {
		t.Fatal(err)
	}
	// A Composer of its own each time: one keeps the setup lock it read
	// for 3 seconds.
	state := func() view.SetupRow {
		t.Helper()
		return sandboxItem(t, s, st, "feat").Repos[0].Setup
	}

	id, err := resume.BeginSetup(st, w, func(string, error) {})
	if err != nil {
		t.Fatal(err)
	}
	s.tmux("new-window", "-d", "-t", "="+w.SessionName()+":", "-n", setupWindowName(w))
	if got := state(); got.State != "running" || !got.Running || got.Failed {
		t.Errorf("a setup still running in its window: %+v, want running", got)
	}
	s.tmux("kill-window", "-t", "="+w.SessionName()+":"+setupWindowName(w))
	if got := state(); got.State != "died" || !got.Failed {
		t.Errorf("a setup whose window went without finishing: %+v, want died, counted as failed", got)
	}
	// wisp setup on a worktree with no session runs in a terminal, with
	// no window, holding the setup lock.
	release, err := setupruns.Hold(setupruns.LockFile(st, w.ID))
	if err != nil {
		t.Fatal(err)
	}
	if got := state(); got.State != "running" || !got.Running || got.Failed {
		t.Errorf("a setup running in a terminal: %+v, want running", got)
	}
	release()
	if _, err := setupruns.Finished(st.DB, id, 3, time.Now(), w.Path); err != nil {
		t.Fatal(err)
	}
	if got := state(); got.State != "failed" || !got.Failed || !got.Rerun {
		t.Errorf("a setup that exited 3: %+v, want failed, to rerun", got)
	}
}

// sandboxItem is the Item a fresh Gather and Assemble make of the sandbox
// task called name.
func sandboxItem(t *testing.T, s *sandbox, st *sqlite.Store, name string) view.Item {
	t.Helper()
	cfg, err := config.LoadFromPath(s.path(".config/wisp/config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := view.New(st, cfg.TasksDir).Gather(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range view.Assemble(f, time.Now()) {
		if it.Name == name {
			return it
		}
	}
	t.Fatalf("no task %s", name)
	return view.Item{}
}

// wisp remove doesn't ask git about a worktree that's gone, and nor does
// the picker.
func TestThePickerCanRemoveAWorktreeWhoseWorktreeIsGone(t *testing.T) {
	it := &view.Item{Name: "gone", Repos: []view.RepoRow{{Repo: "backend", Path: filepath.Join(t.TempDir(), "gone"), Gone: true}}}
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

// The picker's Load reads the items through wispd: the ones view.Assemble
// makes of the store, at wispd's clock (WISP_TEST_NOW).
func TestPickerLoadsThroughWispd(t *testing.T) {
	at := time.Date(2030, 6, 1, 10, 0, 0, 0, time.UTC) // after any real clock running this
	w := testDaemon(t, "WISP_TEST_NOW="+at.Format(time.RFC3339))
	st, err := sqlite.OpenCurrent(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	addTaskWorktree(t, st, "backend", "a")
	addTaskWorktree(t, st, "frontend", "b")
	// a was last used 40 days before wispd's clock: dormant at that time,
	// and not at any real one.
	if _, err := st.DB.Exec("UPDATE worktree SET last_activity_at = ? WHERE name = 'a'", sqlite.Stamp(at.AddDate(0, 0, -40))); err != nil {
		t.Fatal(err)
	}
	f, err := view.New(st, t.TempDir()).Gather(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(view.Assemble(f, at))

	load, _ := pickerLoad(client.New(w.Socket, client.WithKind("picker")), w.Paths, detachedKick)
	items, err := load()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(items); string(got) != string(want) {
		t.Errorf("the picker loaded\n%s\nwant\n%s", got, want)
	}
	if n := w.Fake.Kicked(); n != 0 {
		t.Errorf("launchctl kickstart ran %d times, want none: wispd was up", n)
	}
}

// With wispd down, a reload says so and keeps the rows it has, and kicks
// launchd once, without waiting for it.
func TestPickerShowsWispdDownAndKeepsItsRows(t *testing.T) {
	w := testDaemon(t)
	st, err := sqlite.OpenCurrent(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	addTaskWorktree(t, st, "backend", "a")
	st.Close()

	m, _ := newPicker(client.New(w.Socket, client.WithKind("picker")), w.Paths, detachedKick, false, time.Now)
	next := m.Init() // the first load, then a reload a second later
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(".")}) // its worktree's folder isn't there
	if it := m.Selected(); it == nil || it.Name != "a" {
		t.Fatalf("the picker selected %+v, want a", it)
	}

	w.stop(t)
	m.Update(next()) // the reload
	frame := ansi.Strip(m.View())
	if !strings.Contains(frame, "reload: wispd isn't answering") {
		t.Errorf("the picker doesn't say wispd isn't answering:\n%s", frame)
	}
	if it := m.Selected(); it == nil || it.Name != "a" {
		t.Errorf("the picker selected %+v after the failed reload, want a still", it)
	}
	if m.Restart() {
		t.Error("the picker restarts with wispd down")
	}
	w.Fake.WaitCalls(1)
	if n := w.Fake.Kicked(); n != 1 {
		t.Errorf("launchctl kickstart ran %d times, want once", n)
	}
}

// The picker restarts, to run the wisp on disk, once a reload's reply
// comes from a wispd of another build. It reads the build from the reply
// to GET /v1/tasks: a reload is one call to wispd.
func TestPickerRestartsOnAnotherBuild(t *testing.T) {
	var build atomic.Value
	build.Store(wire.ThisBuild())
	var calls atomic.Int32
	p := clienttest.Stub(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != wire.PathTasks {
			http.NotFound(rw, r)
			return
		}
		rw.Header().Set(wire.HeaderBuild, build.Load().(string))
		_ = json.NewEncoder(rw).Encode(wire.Tasks{Tasks: []wire.Task{}})
	}))
	opt := pickerOptions(client.New(p.Socket, client.WithKind("picker")), p, func() error { return nil }, false, time.Now)
	reload := func() {
		t.Helper()
		if opt.Restart() {
			return
		}
		if _, err := opt.Load(); err != nil {
			t.Fatal(err)
		}
	}
	reload()
	reload()
	if opt.Restart() {
		t.Fatal("the picker restarts while wispd runs its build")
	}
	build.Store("another")
	reload()
	if !opt.Restart() {
		t.Error("the picker doesn't restart once wispd answers with another build")
	}
	if n := calls.Load(); n != 3 {
		t.Errorf("three reloads called wispd %d times, want 3: one each", n)
	}
}

// The picker's x refuses commits on a detached HEAD before asking, since
// no branch keeps them once the worktree goes.
func TestThePickerRefusesToRemoveCommitsOnADetachedHead(t *testing.T) {
	s := newSandbox(t, "")
	clone := s.repo("backend")
	s.run(clone, "git", "checkout", "-q", "--detach")
	s.run(clone, "git", "commit", "-q", "--allow-empty", "-m", "on no branch")
	it := &view.Item{Name: "feat", Repos: []view.RepoRow{{Repo: "backend", Path: clone}}}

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
