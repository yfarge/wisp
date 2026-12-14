package api_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"wisp/lib/common/errs"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// said posts in to path as a caller outside tmux, with env as its
// environment, and gives the lines wispd answered.
func (d daemon) said(path string, env map[string]string, in any) ([]wire.Line, error) {
	var got wire.Said
	err := post(d.clientWithEnv(env), path, in, &got)
	return got.Lines, err
}

// taskOf reads the task name from the store.
func (d daemon) taskOf(t *testing.T, name string) *task.Task {
	t.Helper()
	st, err := sqlite.Open(d.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got, err := task.FindTask(st, name)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func out(text string) wire.Line { return wire.Line{Text: text, Stream: wire.StreamOut} }

// wisp about sets a task's outcome line and records who did, and says what
// it said before: a line, or that it has none now.
func TestAboutSetsAndClearsThroughTheRoute(t *testing.T) {
	d := fixture(t)
	about := func(text string, clear bool) []wire.Line {
		lines, err := d.said(wire.PathAboutTask, nil, wire.About{TaskRef: wire.TaskRef{Ref: "feat-x"}, Text: text, Clear: clear})
		if err != nil {
			t.Fatal(err)
		}
		return lines
	}
	if got, want := about("Retire the exclusion", false), []wire.Line{out("wisp: feat-x: Retire the exclusion")}; !reflect.DeepEqual(got, want) {
		t.Errorf("about said %+v, want %+v", got, want)
	}
	if got := d.taskOf(t, "feat-x").About; got != "Retire the exclusion" {
		t.Errorf("about = %q", got)
	}
	if got, want := about("", true), []wire.Line{out("wisp: feat-x has no outcome line now")}; !reflect.DeepEqual(got, want) {
		t.Errorf("about --clear said %+v, want %+v", got, want)
	}
	if got := d.taskOf(t, "feat-x").About; got != "" {
		t.Errorf("about = %q after --clear", got)
	}
	st, err := sqlite.Open(d.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	evs, err := eventlog.Find(st.DB, eventlog.AboutSet, "feat-x", "", "")
	if err != nil || len(evs) != 2 || evs[0].Detail["about"] != "" || evs[1].Detail["about"] != "Retire the exclusion" || evs[0].Actor.Kind != "user" {
		t.Errorf("about_set events = %+v, %v; want two by the user, newest the empty one", evs, err)
	}
}

// With no task named, it's the task of the caller's folder.
func TestAboutOfNoRefIsTheCallersFolderTask(t *testing.T) {
	d := fixture(t)
	c := d.client(filepath.Join(d.tasksDir, "other", "backend"), "", "")
	var got wire.Said
	if err := post(c, wire.PathAboutTask, wire.About{Text: "Second"}, &got); err != nil {
		t.Fatal(err)
	}
	if d.taskOf(t, "other").About != "Second" || d.taskOf(t, "feat-x").About != "" {
		t.Errorf("the outcome went to the wrong task")
	}
}

// A task that doesn't exist is not found, after the config's warnings,
// as wisp about said them before its error; an old-layout record is
// refused to change; an agent outside any task has no scope.
func TestAboutRefusalsComeBackAsTheCommandSaidThem(t *testing.T) {
	d := fixture(t)
	path := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("bogus = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	warning := wire.Line{Text: `wisp: warning: unknown config key "bogus"`, Stream: wire.StreamErr}
	_, err := d.postAs(wire.PathAboutTask, d.home, nil, wire.About{TaskRef: wire.TaskRef{Ref: "nosuch"}, Text: "x"})
	if we, ok := err.(*wire.Error); !ok || we.Code != string(errs.NotFound) || len(we.Lines) != 1 || we.Lines[0] != warning {
		t.Errorf("about nosuch = %+v, want not found after %+v", err, warning)
	}
	if _, err := d.said(wire.PathAboutTask, nil, wire.About{TaskRef: wire.TaskRef{Ref: "old"}, Text: "x"}); !isCode(err, errs.Conflict) {
		t.Errorf("about of an old-layout task = %v, want conflict", err)
	}
	agent := map[string]string{"AI_AGENT": "claude-code"}
	if _, err := d.said(wire.PathAboutTask, agent, wire.About{TaskRef: wire.TaskRef{Ref: "feat-x"}, Text: "x"}); !isCode(err, errs.RefusedForAgent) {
		t.Errorf("an agent's about = %v, want refused", err)
	}
	if d.taskOf(t, "feat-x").About != "" {
		t.Errorf("a refused about changed the line")
	}
}

// wisp done marks a task with its reason, clears the mark, and clears
// nothing on a task that isn't marked, saying so.
func TestDoneMarksAndClearsThroughTheRoute(t *testing.T) {
	d := fixture(t)
	done := func(reason string, clear bool) ([]wire.Line, error) {
		return d.said(wire.PathDoneTask, nil, wire.Done{TaskRef: wire.TaskRef{Ref: "feat-x"}, Reason: reason, Clear: clear})
	}
	got, err := done("", true)
	if want := []wire.Line{out("wisp: feat-x wasn't marked ready to remove")}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("clearing an unmarked task said %+v, %v; want %+v", got, err, want)
	}
	got, err = done("merged", false)
	const marked = "wisp: feat-x is ready to remove: merged; the user removes it (x in the picker, or wisp remove feat-x)"
	if err != nil || !reflect.DeepEqual(got, []wire.Line{out(marked)}) {
		t.Errorf("done said %+v, %v; want %q", got, err, marked)
	}
	if tk := d.taskOf(t, "feat-x"); tk.DoneReason != "merged" || tk.DoneAt.IsZero() {
		t.Errorf("the mark = %q at %v", tk.DoneReason, tk.DoneAt)
	}
	got, err = done("", true)
	if want := []wire.Line{out("wisp: feat-x is no longer marked ready to remove")}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("done --clear said %+v, %v; want %+v", got, err, want)
	}
	if d.taskOf(t, "feat-x").DoneReason != "" {
		t.Errorf("the mark stayed")
	}
	st, err := sqlite.Open(d.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for kind, n := range map[string]int{eventlog.DoneMarked: 1, eventlog.DoneCleared: 1} {
		if evs, err := eventlog.Find(st.DB, kind, "feat-x", "", ""); err != nil || len(evs) != n {
			t.Errorf("%s events = %+v, %v; want %d", kind, evs, err, n)
		}
	}
}

// A task is marked whole, and an agent marks only what its scope holds.
func TestDoneRefusalsComeBackAsTheCommandSaidThem(t *testing.T) {
	d := fixture(t)
	_, err := d.said(wire.PathDoneTask, nil, wire.Done{TaskRef: wire.TaskRef{Ref: "feat-x/backend"}, Reason: "x"})
	if we, ok := err.(*wire.Error); !ok || we.Code != string(errs.Usage) || we.Message != `a task is marked whole; wisp done <task> "<reason>" marks it` {
		t.Errorf("done of a worktree = %v, want the usage text", err)
	}
	if _, err := d.said(wire.PathDoneTask, map[string]string{"AI_AGENT": "claude-code"}, wire.Done{TaskRef: wire.TaskRef{Ref: "feat-x"}, Reason: "x"}); !isCode(err, errs.RefusedForAgent) {
		t.Errorf("an agent's done = %v, want refused", err)
	}
	if d.taskOf(t, "feat-x").DoneReason != "" {
		t.Errorf("a refused done marked the task")
	}
}

// wisp title names the conversation of the agent in the caller's pane:
// from no pane, or a pane that holds no open agent, there is none, as
// wisp title says.
func TestTitleOutsideAnAgentsPaneIsNotFound(t *testing.T) {
	d := fixture(t)
	const want = "wisp title names the conversation of an agent in a wisp task's pane; this isn't one"
	for name, c := range map[string]*clientCase{
		"outside tmux":         {sock: "", pane: ""},
		"a pane with no agent": {sock: socket, pane: "%1"},
	} {
		var got wire.Said
		err := post(d.client(d.home, c.sock, c.pane), wire.PathTitle, wire.Title{Name: "Mine"}, &got)
		if we, ok := err.(*wire.Error); !ok || we.Code != string(errs.NotFound) || we.Message != want {
			t.Errorf("title %s = %v, want not found %q", name, err, want)
		}
	}
}

type clientCase struct{ sock, pane string }
