package command

import (
	"strings"
	"testing"

	"wisp/lib/domain-task/task"
)

// doneColumnsOf reads a task's done_reason and done_at columns; a NULL
// reads as "NULL".
func (s *sandbox) doneColumnsOf(name string) (reason, at string) {
	s.T.Helper()
	st := s.store()
	defer st.Close()
	if err := st.DB.QueryRow(`SELECT COALESCE(done_reason, 'NULL'), COALESCE(done_at, 'NULL') FROM task WHERE name = ?`, name).Scan(&reason, &at); err != nil {
		s.T.Fatal(err)
	}
	return reason, at
}

func TestDoneMarksAndClears(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	out, err := s.Wisp(s.Home, "done", "P", "merged in #31")
	if err != nil {
		t.Fatalf("wisp done: %v\n%s", err, out)
	}
	const marked = "wisp: P is ready to remove: merged in #31; the user removes it (x in the picker, or wisp remove P)"
	if out != marked {
		t.Errorf("wisp done printed %q, want %q", out, marked)
	}
	st := s.store()
	tk, err := task.FindTask(st, "P")
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	if tk.DoneReason != "merged in #31" || tk.DoneAt.IsZero() {
		t.Errorf("P's mark = %q at %v, want the reason and a time", tk.DoneReason, tk.DoneAt)
	}
	evs := s.events("done_marked", "P", "")
	if len(evs) != 1 || len(evs[0].Detail) != 1 || evs[0].Detail["reason"] != "merged in #31" {
		t.Errorf("done_marked events = %+v, want one with detail {reason: merged in #31}", evs)
	}

	out, err = s.Wisp(s.Home, "done", "P", "--clear")
	if err != nil {
		t.Fatalf("wisp done --clear: %v\n%s", err, out)
	}
	if want := "wisp: P is no longer marked ready to remove"; out != want {
		t.Errorf("wisp done --clear printed %q, want %q", out, want)
	}
	if reason, at := s.doneColumnsOf("P"); reason != "NULL" || at != "NULL" {
		t.Errorf("after --clear done_reason = %s, done_at = %s, want both NULL", reason, at)
	}
	if got := s.events("done_cleared", "P", ""); len(got) != 1 {
		t.Errorf("done_cleared events = %+v, want one", got)
	}

	// With one argument it's the task you're in.
	if out, err := s.Wisp(s.Path("worktrees/P/backend"), "done", "abandoned"); err != nil {
		t.Fatalf("wisp done from inside: %v\n%s", err, out)
	}
	if reason, _ := s.doneColumnsOf("P"); reason != "abandoned" {
		t.Errorf("done_reason = %q after marking from inside, want abandoned", reason)
	}
}

// Clearing a task that isn't marked changes nothing, records nothing, and
// says so.
func TestClearingAnUnmarkedTaskSaysSo(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	out, err := s.Wisp(s.Home, "done", "P", "--clear")
	if err != nil {
		t.Fatalf("wisp done --clear: %v\n%s", err, out)
	}
	if want := "wisp: P wasn't marked ready to remove"; out != want {
		t.Errorf("wisp done --clear printed %q, want %q", out, want)
	}
	if got := s.events("done_cleared", "P", ""); len(got) != 0 {
		t.Errorf("done_cleared events = %+v, want none", got)
	}
	if reason, at := s.doneColumnsOf("P"); reason != "NULL" || at != "NULL" {
		t.Errorf("done_reason = %s, done_at = %s, want both NULL", reason, at)
	}
}

// With one argument outside any task, done has no task to mark.
func TestDoneOutsideATaskSaysSo(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	out, err := s.Wisp(s.Home, "done", "x")
	const want = "wisp: you're not in a task; name one"
	if err == nil || err.Error() != "exit status 1" || out != want {
		t.Errorf("wisp done x outside a task: err = %v, output %q, want exit 1 saying %q", err, out, want)
	}
	if got := s.events("done_marked", "", ""); len(got) != 0 {
		t.Errorf("done_marked events = %+v, want none", got)
	}
}

func TestDoneRefusesAWorktreeAndAnEmptyReason(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	const usage = `usage: wisp done [<task>] "<reason>" | wisp done [<task>] --clear`
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"done", "P/backend", "x"}, `a task is marked whole; wisp done <task> "<reason>" marks it`},
		{[]string{"done", "P/backend", "--clear"}, `a task is marked whole; wisp done <task> "<reason>" marks it`},
		{[]string{"done", "P", "  "}, usage},
		{[]string{"done"}, usage},
		{[]string{"done", "P", "x", "y"}, usage},
		{[]string{"done", "P", "x", "--clear"}, usage},
	} {
		out, err := s.Wisp(s.Home, c.args...)
		if err == nil || err.Error() != "exit status 1" || !strings.Contains(out, c.want) {
			t.Errorf("wisp %v: err = %v, output %q, want exit 1 saying %q", c.args, err, out, c.want)
		}
	}
	if reason, at := s.doneColumnsOf("P"); reason != "NULL" || at != "NULL" {
		t.Errorf("done_reason = %s, done_at = %s after the refusals, want both NULL", reason, at)
	}
	if got := s.events("done_marked", "P", ""); len(got) != 0 {
		t.Errorf("done_marked events = %+v, want none", got)
	}
}

func TestInfoShowsTheMark(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if out, _ := s.Wisp(s.Home, "info", "P"); len(rowsKeyed(out, "done")) != 0 {
		t.Errorf("wisp info shows a done row before any mark:\n%s", out)
	}
	if out, err := s.Wisp(s.Home, "about", "P", "the goal"); err != nil {
		t.Fatalf("wisp about: %v\n%s", err, out)
	}
	if out, err := s.Wisp(s.Home, "done", "P", "merged in #31"); err != nil {
		t.Fatalf("wisp done: %v\n%s", err, out)
	}
	out, err := s.Wisp(s.Home, "info", "P")
	if err != nil {
		t.Fatalf("wisp info: %v\n%s", err, out)
	}
	rows := rowsKeyed(out, "done")
	if len(rows) != 1 || !strings.HasPrefix(rows[0], "merged in #31 (marked ") || !strings.HasSuffix(rows[0], ")") {
		t.Fatalf("done rows = %q, want one reading `merged in #31 (marked <Jan 2 15:04>)`\n%s", rows, out)
	}
	keys := infoKeys(out)
	if len(keys) < 3 || keys[0] != "task" || keys[1] != "about" || keys[2] != "done" {
		t.Errorf("info keys = %v, want task, about, done first", keys)
	}
}

// The done row comes before the parent and sub task rows. An archived sub
// task is still a task, so info still names it.
func TestInfoShowsTheMarkBeforeParentAndSubTasks(t *testing.T) {
	s := subTaskSandbox(t, []string{"P", "C", "G"}, map[string]string{"C": "P", "G": "C"})
	if out, err := s.Wisp(s.Home, "done", "C", "merged in #31"); err != nil {
		t.Fatalf("wisp done: %v\n%s", err, out)
	}
	if out, err := s.Wisp(s.Home, "archive", "G"); err != nil {
		t.Fatalf("wisp archive G: %v\n%s", err, out)
	}
	out := s.info("C")
	keys := infoKeys(out)
	if len(keys) < 4 || keys[0] != "task" || keys[1] != "done" || keys[2] != "parent" || keys[3] != "sub task" {
		t.Errorf("info keys = %v, want task, done, parent, sub task first", keys)
	}
	if !hasRow(out, "parent", "P") || !hasRow(out, "sub task", "G") {
		t.Errorf("wisp info C with G archived:\n%s\nwant a parent P row and a sub task G row", out)
	}
}
