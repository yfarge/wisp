package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/gateway/sqlite"
)

var (
	self  = Owner{PID: 1001, Started: "Fri Dec 11 09:00:00 2026"}
	other = Owner{PID: 2002, Started: "Fri Dec 11 08:00:00 2026"}
	user  = actor.Actor{Kind: actor.User}
	key   = string(qidtest.ID[qid.Task](1))

	otherKey = string(qidtest.ID[qid.Task](2))
)

// rig is an engine over a temp store, with a stopped clock, a Sleep that
// only records, and the lines it prints.
type rig struct {
	t      *testing.T
	st     *sqlite.Store
	reg    *Registry
	o      Options
	out    *bytes.Buffer
	sleeps *[]time.Duration
}

func newRig(t *testing.T, ws ...Workflow) *rig {
	t.Helper()
	out, sleeps := &bytes.Buffer{}, &[]time.Duration{}
	return &rig{
		t: t, st: openStore(t), reg: NewRegistry(ws...), out: out, sleeps: sleeps,
		o: Options{
			Now:   func() time.Time { return at },
			Sleep: func(d time.Duration) { *sleeps = append(*sleeps, d) },
			Self:  self,
			Alive: func(o Owner) (bool, error) { return o == self, nil },
			Out:   out,
		},
	}
}

func (r *rig) engine() *Engine { return New(r.st, r.reg, r.o) }

// start starts a run of workflow on key as the user, with plan.
func (r *rig) start(workflow string, plan Plan) Run {
	r.t.Helper()
	got, err := r.engine().Start(actor.With(context.Background(), user),
		Begin{Workflow: workflow, Plan: plan, LockKey: key, TaskID: qid.Qid(key), Task: "T", Env: []string{"PATH=/bin"}})
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

func (r *rig) execute(id ID) (Run, error) {
	return r.engine().Execute(context.Background(), id, nil)
}

func (r *rig) get(id ID) Run {
	r.t.Helper()
	got, err := Get(r.st.DB, id)
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

// sql runs a statement the test needs, such as a crash's leftovers.
func (r *rig) sql(q string, args ...any) {
	r.t.Helper()
	if _, err := r.st.DB.Exec(q, args...); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) count(q string, args ...any) int {
	r.t.Helper()
	var n int
	if err := r.st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

func states(run Run) []activity.State {
	var out []activity.State
	for _, a := range run.Activities {
		out = append(out, a.State)
	}
	return out
}

// checked is a checked activity with do, whose probe can't tell; a nil
// do does nothing.
func checked(do func(context.Context, activity.Call) (any, error)) activity.Def {
	if do == nil {
		do = func(context.Context, activity.Call) (any, error) { return nil, nil }
	}
	return activity.Def{Kind: activity.Checked, Do: do,
		Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.Unknown, nil }}
}

func steps(names ...string) Plan {
	var p Plan
	for _, n := range names {
		p.Steps = append(p.Steps, Step{Name: n})
	}
	return p
}

func TestStartWritesTheRunItsPlanAndItsLock(t *testing.T) {
	nop := func(context.Context, activity.Call) (any, error) { return nil, nil }
	v1 := Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": {Kind: activity.Local, Do: nop}}}
	v2 := Workflow{Name: "test", Version: 2, Activities: map[string]activity.Def{
		"a": {Kind: activity.Local, Do: nop},
		"b": checked(nop),
		"c": {Kind: activity.Unchecked, Do: nop},
	}}
	r := newRig(t, v2, v1)
	agent := actor.Actor{Kind: actor.Agent, Task: "P", TaskID: string(qidtest.ID[qid.Task](9)), Pane: "%3",
		Scope: actor.Scope{Tasks: []string{"x"}}}
	env := []string{"PATH=/bin", "GH_TOKEN=t", "anthropic_api_key=k", "DB_PASSWORD=p", "SSH_PASSPHRASE=s",
		"AWS_CREDENTIALS=c", "MY_Secret_X=x", "HOME=/h"}
	plan := Plan{Steps: []Step{{Name: "a"}, {Name: "b:x", Args: map[string]int{"n": 1}}, {Name: "c"}}, Pivot: "b:x"}
	started, err := r.engine().Start(actor.With(context.Background(), agent), Begin{
		Workflow: "test", Plan: plan, LockKey: key, TaskID: qid.Qid(key), Task: "T",
		Input: map[string]string{"name": "T"}, Env: env, MakesTask: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	got := r.get(started.ID)
	if !reflect.DeepEqual(got, started) {
		t.Errorf("Start returned %+v\nbut the row reads %+v", started, got)
	}
	want := agent
	want.Scope = actor.Scope{}
	if !reflect.DeepEqual(got.Caller, want) {
		t.Errorf("caller = %+v, want %+v without its scope", got.Caller, want)
	}
	var raw string
	if err := r.st.DB.QueryRow("SELECT caller FROM workflow_run").Scan(&raw); err != nil || strings.Contains(strings.ToLower(raw), "scope") {
		t.Errorf("caller column = %s, %v; want no scope", raw, err)
	}
	if want := []string{"PATH=/bin", "HOME=/h"}; !reflect.DeepEqual(got.Env, want) {
		t.Errorf("env = %q, want %q: no secret-named variable", got.Env, want)
	}
	if got.Workflow != "test" || got.Version != 2 || got.State != Running || got.Owner != self || got.Epoch != 0 ||
		got.Pivot != 2 || !got.MakesTask || got.Task != "T" || got.TaskID != qid.Qid(key) || string(got.Input) != `{"name":"T"}` {
		t.Errorf("run = %+v; want test v2, running, owned by this process, epoch 0, pivot 2, making T", got)
	}
	wantActs := []activity.Row{
		{Seq: 1, Name: "a", Kind: activity.Local, State: activity.Pending},
		{Seq: 2, Name: "b:x", Kind: activity.Checked, Args: json.RawMessage(`{"n":1}`), State: activity.Pending},
		{Seq: 3, Name: "c", Kind: activity.Unchecked, State: activity.Pending},
	}
	if !reflect.DeepEqual(got.Activities, wantActs) {
		t.Errorf("activities = %+v\nwant %+v", got.Activities, wantActs)
	}
	if n := r.count("SELECT count(*) FROM workflow_lock WHERE key = ? AND run_id = ?", key, string(got.ID)); n != 1 {
		t.Errorf("the run holds %s %d times, want once", key, n)
	}

	// A plan naming an activity the workflow hasn't is wisp's bug, and
	// writes nothing.
	_, err = r.engine().Start(actor.With(context.Background(), user), Begin{Workflow: "test", Plan: steps("zzz"), LockKey: otherKey, TaskID: qid.Qid(otherKey), Task: "T"})
	if err == nil || r.count("SELECT count(*) FROM workflow_run") != 1 {
		t.Errorf("Start(unknown activity) = %v; want an error and no row", err)
	}
}

// A run locks the task it acts on. Another key would let a second run on
// that task past the lock, to fail on the table's one-unfinished-run-per-
// task index with a raw error rather than a *BusyError.
func TestStartRefusesALockKeyThatIsntItsTask(t *testing.T) {
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": checked(nil)}})
	for _, b := range []Begin{
		{LockKey: otherKey, TaskID: qid.Qid(key)},
		{LockKey: key},
	} {
		b.Workflow, b.Plan, b.Task = "test", steps("a"), "T"
		_, err := r.engine().Start(actor.With(context.Background(), user), b)
		if errs.CodeOf(err) != errs.Internal || err.Error() != fmt.Sprintf("a test run locks %s but acts on task %q", b.LockKey, b.TaskID) {
			t.Errorf("Start(key %s, task %q) = %v; want an internal error naming both", b.LockKey, b.TaskID, err)
		}
	}
	if n := r.count("SELECT count(*) FROM workflow_run"); n != 0 {
		t.Errorf("%d runs written, want none", n)
	}
}

func TestStartRefusesWithoutACaller(t *testing.T) {
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": checked(nil)}})
	_, err := r.engine().Start(context.Background(), Begin{Workflow: "test", Plan: steps("a"), LockKey: key, TaskID: qid.Qid(key), Task: "T"})
	if !errors.Is(err, check.ErrNoCaller) {
		t.Errorf("Start with no caller = %v, want ErrNoCaller", err)
	}
	if n := r.count("SELECT count(*) FROM workflow_run"); n != 0 {
		t.Errorf("%d runs written, want none", n)
	}
}

func TestStartRefusesABusyTask(t *testing.T) {
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": checked(nil)}})
	holder := r.start("test", steps("a"))
	r.sql("UPDATE workflow_run SET owner_pid = ?, owner_started = ? WHERE id = ?", other.PID, other.Started, string(holder.ID))

	busy := func(alive func(Owner) (bool, error)) *BusyError {
		t.Helper()
		r.o.Alive = alive
		_, err := r.engine().Start(actor.With(context.Background(), user),
			Begin{Workflow: "test", Plan: steps("a"), LockKey: key, TaskID: qid.Qid(key), Task: "T"})
		var b *BusyError
		if !errors.As(err, &b) || errs.CodeOf(err) != errs.Conflict {
			t.Fatalf("Start on a held key = %v, want a *BusyError coded conflict", err)
		}
		if b.Holder.ID != holder.ID {
			t.Errorf("holder = %s, want %s", b.Holder.ID, holder.ID)
		}
		return b
	}
	live := busy(func(o Owner) (bool, error) { return o == other, nil })
	if live.Interrupted {
		t.Error("a live owner's run reads as interrupted")
	}
	if want := fmt.Sprintf("T is busy: test run %s (pid 2002)", holder.DisplayID); live.Error() != want {
		t.Errorf("text = %q, want %q", live.Error(), want)
	}
	if dead := busy(func(Owner) (bool, error) { return false, nil }); !dead.Interrupted {
		t.Error("a dead owner's run doesn't read as interrupted")
	}
	if unknown := busy(func(Owner) (bool, error) { return false, errors.New("ps failed") }); unknown.Interrupted {
		t.Error("a run whose owner ps couldn't check reads as interrupted; want it taken as live")
	}

	r.sql("UPDATE workflow_run SET state = 'parked', reason = 'stopped' WHERE id = ?", string(holder.ID))
	_, err := r.engine().Start(actor.With(context.Background(), user),
		Begin{Workflow: "test", Plan: steps("a"), LockKey: key, TaskID: qid.Qid(key), Task: "T"})
	var p *ParkedError
	if !errors.As(err, &p) || errs.CodeOf(err) != errs.Parked || p.Run.ID != holder.ID {
		t.Fatalf("Start on a key a parked run holds = %v, want a *ParkedError naming it", err)
	}
	if want := fmt.Sprintf("T has a parked test run: wisp workflow show %s", holder.DisplayID); err.Error() != want {
		t.Errorf("text = %q, want %q", err.Error(), want)
	}
	if n := r.count("SELECT count(*) FROM workflow_run"); n != 1 {
		t.Errorf("%d runs, want only the holder", n)
	}
}

func TestExecuteRunsInOrderAndCompletes(t *testing.T) {
	var order []string
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": {Kind: activity.Local, Do: func(_ context.Context, c activity.Call) (any, error) {
			order = append(order, "a")
			return map[string]int{"n": 1}, nil
		}},
		"b": checked(func(_ context.Context, c activity.Call) (any, error) {
			order = append(order, "b:"+string(c.Outputs["a"])+string(c.Args))
			return "from b", nil
		}),
		"c": {Kind: activity.Unchecked, Do: func(_ context.Context, c activity.Call) (any, error) {
			order = append(order, "c:"+string(c.Outputs["b:x"]))
			return nil, nil
		}},
	}})
	plan := Plan{Steps: []Step{{Name: "a"}, {Name: "b:x", Args: []int{7}}, {Name: "c"}}}
	run := r.start("test", plan)

	got, err := r.execute(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", `b:{"n":1}[7]`, `c:"from b"`}; !reflect.DeepEqual(order, want) {
		t.Errorf("ran %q, want %q", order, want)
	}
	if !reflect.DeepEqual(got, r.get(run.ID)) {
		t.Errorf("Execute returned %+v, not the row", got)
	}
	if got.State != Completed || !got.EndedAt.Equal(at) || got.Env != nil || got.Owner != (Owner{}) {
		t.Errorf("run = %+v; want completed, ended, no env and no owner", got)
	}
	if n := r.count("SELECT count(*) FROM workflow_run WHERE env IS NULL"); n != 1 {
		t.Error("env isn't NULL at the end")
	}
	if n := r.count("SELECT count(*) FROM workflow_lock"); n != 0 {
		t.Error("the lock is still held")
	}
	for _, a := range got.Activities {
		if a.State != activity.Done || a.Attempts != 1 || !a.FinishedAt.Equal(at) {
			t.Errorf("activity %+v; want done after 1 attempt", a)
		}
	}
	if string(got.Activities[1].Output) != `"from b"` {
		t.Errorf("b's output = %s", got.Activities[1].Output)
	}
	if r.out.Len() != 0 {
		t.Errorf("printed %q, want nothing", r.out)
	}

	if _, err := r.execute(run.ID); errs.CodeOf(err) != errs.Conflict {
		t.Errorf("Execute(an ended run) = %v, want a conflict", err)
	}
}

// A local activity's writes and events commit with its checkpoint, or not
// at all.
func TestALocalActivityCommitsWithItsCheckpoint(t *testing.T) {
	failAt := ""
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": {Kind: activity.Local, Do: func(ctx context.Context, c activity.Call) (any, error) {
			if _, err := c.Tx.Exec("INSERT INTO scratch (run) VALUES (?)", string(log.RunOf(ctx))); err != nil {
				return nil, err
			}
			return nil, log.RecordIn(ctx, c.Tx, log.Event{Kind: log.TaskCreated, Task: "T", At: at})
		}},
	}})
	r.o.Fail = func(workflow, name string) error {
		if workflow+"/"+name == failAt {
			return errors.New("failpoint")
		}
		return nil
	}
	r.sql("CREATE TABLE scratch (run TEXT)")

	ok := r.start("test", steps("a"))
	if _, err := r.execute(ok.ID); err != nil {
		t.Fatal(err)
	}
	if r.count("SELECT count(*) FROM scratch WHERE run = ?", string(ok.ID)) != 1 ||
		r.count("SELECT count(*) FROM event WHERE json_extract(source, '$.run_id') = ? AND json_extract(source, '$.kind') = 'user'", string(ok.ID)) != 1 {
		t.Error("a done local activity's row or event (naming the run and its caller) isn't there")
	}

	failAt = "test/a"
	failed := r.start("test", steps("a"))
	_, err := r.execute(failed.ID)
	if err == nil || err.Error() != "failpoint" {
		t.Fatalf("Execute = %v, want the failpoint's error", err)
	}
	if n := r.count("SELECT count(*) FROM scratch WHERE run = ?", string(failed.ID)); n != 0 {
		t.Errorf("%d rows of the failed activity committed, want none", n)
	}
	if n := r.count("SELECT count(*) FROM event WHERE json_extract(source, '$.run_id') = ?", string(failed.ID)); n != 0 {
		t.Errorf("%d events of the failed activity committed, want none", n)
	}
	got := r.get(failed.ID)
	a := got.Activities[0]
	if a.State != activity.Pending || a.Attempts != 3 || a.Error != "failpoint" {
		t.Errorf("activity = %+v; want still pending, after 3 attempts, with the error", a)
	}
	if got.State != Failed || got.Error != "failpoint" {
		t.Errorf("run = %s (%q), want failed with the error", got.State, got.Error)
	}
}

func TestACheckedActivityIsStartedBeforeItRuns(t *testing.T) {
	var seen activity.Row
	var r *rig
	r = newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": checked(func(ctx context.Context, _ activity.Call) (any, error) {
			run, err := Get(r.st.DB, ID(log.RunOf(ctx)))
			seen = run.Activities[0]
			return nil, err
		}),
	}})
	run := r.start("test", steps("a"))
	if _, err := r.execute(run.ID); err != nil {
		t.Fatal(err)
	}
	if seen.State != activity.Started || seen.Attempts != 1 || !seen.StartedAt.Equal(at) {
		t.Errorf("Do saw its row as %+v; want started, attempt 1", seen)
	}
}

// crashed makes run look cut short at seq: started there, its owner gone.
func (r *rig) crashed(run Run, seq int) {
	r.t.Helper()
	r.sql("UPDATE workflow_activity SET state = 'started', attempts = 1, started_at = ? WHERE run_id = ? AND seq = ?",
		sqlite.Stamp(at), string(run.ID), seq)
	r.sql("UPDATE workflow_run SET owner_pid = ?, owner_started = ?, epoch = 1 WHERE id = ?", other.PID, other.Started, string(run.ID))
}

func TestResumeProbesAStartedCheckedActivity(t *testing.T) {
	for _, c := range []struct {
		outcome probe.Outcome
		ran     bool
		state   State
	}{
		{probe.Happened, false, Completed},
		{probe.NotHappened, true, Completed},
		{probe.Unknown, false, Parked},
	} {
		t.Run(c.outcome.String(), func(t *testing.T) {
			ran, nextRan := false, false
			r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
				"a": {Kind: activity.Checked,
					Do: func(context.Context, activity.Call) (any, error) { ran = true; return nil, nil },
					Probe: func(ctx context.Context, _ activity.Call) (probe.Outcome, error) {
						if _, ok := actor.From(ctx); !ok {
							t.Error("the probe ran with no caller")
						}
						return c.outcome, nil
					}},
				"b": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { nextRan = true; return nil, nil }},
			}})
			run := r.start("test", steps("a", "b"))
			r.crashed(run, 1)

			got, err := r.execute(run.ID)
			if ran != c.ran {
				t.Errorf("Do ran = %v, want %v", ran, c.ran)
			}
			if got.State != c.state {
				t.Errorf("state = %s, want %s", got.State, c.state)
			}
			if c.state == Completed {
				if err != nil || !reflect.DeepEqual(states(got), []activity.State{activity.Done, activity.Done}) {
					t.Errorf("Execute = %v, activities %v; want both done", err, states(got))
				}
				return
			}
			var p *ParkedError
			if !errors.As(err, &p) || errs.CodeOf(err) != errs.Parked {
				t.Fatalf("Execute = %v, want a *ParkedError", err)
			}
			reason := fmt.Sprintf("couldn't tell whether a happened; wisp workflow resume %[1]s goes on, wisp workflow cancel %[1]s undoes it", run.DisplayID)
			if want := fmt.Sprintf("T: test parked at a: %s; wisp workflow show %s", reason, run.DisplayID); err.Error() != want {
				t.Errorf("text = %q, want %q", err.Error(), want)
			}
			if got.Reason != reason || got.Owner != (Owner{}) || nextRan {
				t.Errorf("run = %+v (b ran: %v); want parked with the reason, no owner, b not run", got, nextRan)
			}
			if !reflect.DeepEqual(states(got), []activity.State{activity.Started, activity.Pending}) {
				t.Errorf("activities = %v, want a still started", states(got))
			}
			if n := r.count("SELECT count(*) FROM workflow_lock WHERE run_id = ?", string(run.ID)); n != 1 {
				t.Error("a parked run let go of its lock")
			}
		})
	}
}

// A probe that can't tell parks the run with its ways out: before the
// pivot, resume or cancel; at the pivot or past it, which a cancel can't
// undo, resume or abandon.
func TestAProbeThatCantTellNamesTheWaysOut(t *testing.T) {
	for _, c := range []struct {
		name, at, want string
	}{
		{"before the pivot", "a", "couldn't tell whether a happened: it can't say; wisp workflow resume %[1]s goes on, wisp workflow cancel %[1]s undoes it"},
		{"at the pivot", "b", "couldn't tell whether b happened: it can't say; wisp workflow resume %[1]s goes on, or wisp workflow cancel --abandon %[1]s leaves it as it is"},
		{"past the pivot", "c", "couldn't tell whether c happened: it can't say; wisp workflow resume %[1]s goes on, or wisp workflow cancel --abandon %[1]s leaves it as it is"},
	} {
		t.Run(c.name, func(t *testing.T) {
			def := activity.Def{Kind: activity.Checked,
				Do: func(context.Context, activity.Call) (any, error) { return nil, nil },
				Probe: func(context.Context, activity.Call) (probe.Outcome, error) {
					return probe.Unknown, errors.New("it can't say")
				}}
			r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": def, "b": def, "c": def}})
			plan := steps("a", "b", "c")
			plan.Pivot = "b"
			run := r.start("test", plan)
			seq := map[string]int{"a": 1, "b": 2, "c": 3}[c.at]
			for done := 1; done < seq; done++ {
				r.sql("UPDATE workflow_activity SET state = 'done', attempts = 1 WHERE run_id = ? AND seq = ?", string(run.ID), done)
			}
			r.crashed(run, seq)

			got, err := r.execute(run.ID)
			if errs.CodeOf(err) != errs.Parked || got.State != Parked {
				t.Fatalf("Execute = %v, state %s; want parked", err, got.State)
			}
			if want := fmt.Sprintf(c.want, run.DisplayID); got.Reason != want {
				t.Errorf("reason %q\nwant   %q", got.Reason, want)
			}
		})
	}
}

func TestResumeRerunsAStartedUncheckedActivityAndSaysSo(t *testing.T) {
	runs := 0
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"teardown": {Kind: activity.Unchecked, Do: func(context.Context, activity.Call) (any, error) { runs++; return nil, nil }},
	}})
	run := r.start("test", steps("teardown:backend"))
	r.crashed(run, 1)

	got, err := r.execute(run.ID)
	if err != nil || got.State != Completed || runs != 1 {
		t.Fatalf("Execute = %v, state %s, ran %d times; want completed, run once more", err, got.State, runs)
	}
	if want := "wisp: ran teardown:backend again: it may have run before\n"; r.out.String() != want {
		t.Errorf("printed %q, want %q", r.out, want)
	}
	if a := got.Activities[0]; a.Attempts != 2 {
		t.Errorf("attempts = %d, want 2", a.Attempts)
	}
}

func TestRetriesAnUncodedFailure(t *testing.T) {
	for _, kind := range []activity.Kind{activity.Local, activity.Checked} {
		t.Run(string(kind), func(t *testing.T) {
			tries := 0
			def := activity.Def{Kind: kind, Do: func(context.Context, activity.Call) (any, error) {
				if tries++; tries < 3 {
					return nil, errors.New("flaky")
				}
				return "ok", nil
			}}
			def.Probe = checked(nil).Probe
			r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": def}})
			run := r.start("test", steps("a"))

			got, err := r.execute(run.ID)
			if err != nil || got.State != Completed {
				t.Fatalf("Execute = %v, state %s; want completed", err, got.State)
			}
			if want := []time.Duration{500 * time.Millisecond, 2 * time.Second}; !reflect.DeepEqual(*r.sleeps, want) {
				t.Errorf("slept %v, want %v", *r.sleeps, want)
			}
			if a := got.Activities[0]; a.Attempts != 3 || a.State != activity.Done || string(a.Output) != `"ok"` {
				t.Errorf("activity = %+v; want done after 3 attempts", a)
			}
			want := "wisp: a failed (flaky); trying again in 500ms (2 of 3)\n" +
				"wisp: a failed (flaky); trying again in 2s (3 of 3)\n"
			if r.out.String() != want {
				t.Errorf("printed %q, want %q", r.out, want)
			}
		})
	}
}

func TestCodedFailuresAndUncheckedActivitiesAreNotRetried(t *testing.T) {
	for _, c := range []struct {
		name string
		kind activity.Kind
		err  error
	}{
		{"conflict", activity.Checked, errs.New(errs.Conflict, "it changed")},
		{"usage", activity.Local, errs.New(errs.Usage, "bad")},
		{"refused", activity.Checked, &check.Refusal{Kind: "agent", What: "remove a task", Reasons: []string{"not its own"}}},
		{"no caller", activity.Local, check.ErrNoCaller},
		{"unchecked", activity.Unchecked, errors.New("script failed")},
	} {
		t.Run(c.name, func(t *testing.T) {
			tries, nextRan := 0, false
			def := checked(func(context.Context, activity.Call) (any, error) { tries++; return nil, c.err })
			def.Kind = c.kind
			r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
				"a": def,
				"b": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { nextRan = true; return nil, nil }},
			}})
			run := r.start("test", steps("a", "b"))

			got, err := r.execute(run.ID)
			if err != c.err {
				t.Errorf("Execute = %v, want the activity's error as it was", err)
			}
			if tries != 1 || len(*r.sleeps) != 0 || r.out.Len() != 0 || nextRan {
				t.Errorf("tried %d times, slept %v, printed %q, b ran %v; want one try and nothing else", tries, *r.sleeps, r.out, nextRan)
			}
			want := activity.Failed
			if c.kind == activity.Local {
				want = activity.Pending
			}
			if a := got.Activities[0]; got.State != Failed || a.State != want || a.Error != c.err.Error() || a.Attempts != 1 {
				t.Errorf("run %s, activity %+v; want failed, the activity %s with the error", got.State, a, want)
			}
			if n := r.count("SELECT count(*) FROM workflow_lock"); n != 0 {
				t.Error("a failed run still holds its lock")
			}
		})
	}
}

func TestABestEffortFailureIsAWarning(t *testing.T) {
	nextRan := false
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"links": {Kind: activity.Unchecked, BestEffort: true,
			Do: func(context.Context, activity.Call) (any, error) { return nil, errors.New("no folder") }},
		"b": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { nextRan = true; return nil, nil }},
	}})
	run := r.start("test", steps("links", "b"))

	got, err := r.execute(run.ID)
	if err != nil || got.State != Completed || !nextRan {
		t.Fatalf("Execute = %v, state %s, b ran %v; want completed", err, got.State, nextRan)
	}
	if a := got.Activities[0]; a.State != activity.Done || a.Error != "no folder" {
		t.Errorf("activity = %+v; want done, its error kept", a)
	}
	if want := "wisp: warning: links failed: no folder\n"; r.out.String() != want {
		t.Errorf("printed %q, want %q", r.out, want)
	}
}

// Two engines execute one run at once: one claims it, and the other is
// told which pid has it. The activity holds the winner until the loser
// has returned.
func TestOnlyOneProcessClaimsARun(t *testing.T) {
	entered, release := make(chan struct{}, 2), make(chan struct{})
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": checked(func(context.Context, activity.Call) (any, error) {
			entered <- struct{}{}
			<-release
			return nil, nil
		}),
	}})
	r.o.Alive = func(o Owner) (bool, error) { return o == self || o == other, nil }
	run := r.start("test", steps("a"))
	one := r.engine()
	r.o.Self = other
	two := r.engine()

	type result struct {
		who Owner
		err error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, e := range []struct {
		e   *Engine
		who Owner
	}{{one, self}, {two, other}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.e.Execute(context.Background(), run.ID, nil)
			results <- result{e.who, err}
		}()
	}
	var loser result
	select {
	case loser = <-results:
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("neither Execute returned: want the loser to return while the winner's activity waits")
	}
	close(release)
	wg.Wait()
	winner := <-results

	if winner.err != nil {
		t.Errorf("the winner's Execute = %v", winner.err)
	}
	if len(entered) != 1 {
		t.Errorf("the activity ran %d times, want once", len(entered))
	}
	if errs.CodeOf(loser.err) != errs.Conflict {
		t.Fatalf("the loser's Execute = %v, want a conflict", loser.err)
	}
	if want := fmt.Sprintf("run %s is being run by pid %d", run.DisplayID, winner.who.PID); loser.err.Error() != want {
		t.Errorf("text = %q, want %q", loser.err, want)
	}
}

// A pid the system gave to another process (another start time) isn't
// the run's owner, so the run is claimed.
func TestAReusedPidIsNotTheOwner(t *testing.T) {
	var during Run
	var r *rig
	r = newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": checked(func(ctx context.Context, _ activity.Call) (any, error) {
			var err error
			during, err = Get(r.st.DB, ID(log.RunOf(ctx)))
			return nil, err
		}),
	}})
	reused := Owner{PID: 4242, Started: "Thu Dec 10 07:00:00 2026"}
	r.o.Alive = func(o Owner) (bool, error) { return o.PID == 4242 && o.Started == "Fri Dec 11 08:30:00 2026", nil }
	run := r.start("test", steps("a"))
	r.sql("UPDATE workflow_run SET owner_pid = ?, owner_started = ? WHERE id = ?", reused.PID, reused.Started, string(run.ID))

	got, err := r.execute(run.ID)
	if err != nil || got.State != Completed {
		t.Fatalf("Execute = %v, state %s; want completed", err, got.State)
	}
	if during.Owner != self || during.Epoch != 1 {
		t.Errorf("while running, owner %+v, epoch %d; want this process, epoch 1", during.Owner, during.Epoch)
	}
}

// When ps can't say whether the owner runs, the owner counts as live: the
// run isn't claimed, and the user can try again.
func TestAFailingPsDoesntLetTheRunBeClaimed(t *testing.T) {
	for _, c := range []struct {
		name  string
		alive func(Owner) (bool, error)
		setup func(t *testing.T)
	}{
		{"an Alive that fails", func(Owner) (bool, error) { return false, errors.New("ps: out of memory") }, func(*testing.T) {}},
		{"no ps on PATH", nil, func(t *testing.T) { t.Setenv("PATH", t.TempDir()) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			ran := false
			r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
				"a": checked(func(context.Context, activity.Call) (any, error) { ran = true; return nil, nil }),
			}})
			run := r.start("test", steps("a"))
			r.sql("UPDATE workflow_run SET owner_pid = ?, owner_started = ? WHERE id = ?", other.PID, other.Started, string(run.ID))
			r.o.Alive = c.alive
			c.setup(t)

			_, err := r.execute(run.ID)
			if errs.CodeOf(err) != errs.Conflict || !strings.Contains(err.Error(), "try again") {
				t.Errorf("Execute = %v, want a conflict to try again", err)
			}
			if got := r.get(run.ID); ran || got.Epoch != 0 || got.Owner != other {
				t.Errorf("ran %v, epoch %d, owner %+v; want the run untouched", ran, got.Epoch, got.Owner)
			}
		})
	}
}

// Another process claims the run while an activity runs. The first
// engine's next write finds the epoch moved: it stops with ErrLostClaim
// and writes nothing more.
func TestEveryWriteChecksTheEpoch(t *testing.T) {
	nextRan := false
	var r *rig
	r = newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": checked(func(ctx context.Context, _ activity.Call) (any, error) {
			_, err := r.st.DB.Exec("UPDATE workflow_run SET epoch = epoch + 1, owner_pid = ?, owner_started = ? WHERE id = ?",
				other.PID, other.Started, string(log.RunOf(ctx)))
			return "lost", err
		}),
		"b": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { nextRan = true; return nil, nil }},
	}})
	run := r.start("test", steps("a", "b"))

	_, err := r.execute(run.ID)
	if !errors.Is(err, ErrLostClaim) || errs.CodeOf(err) != errs.Internal {
		t.Fatalf("Execute = %v, want ErrLostClaim", err)
	}
	got := r.get(run.ID)
	if nextRan || got.State != Running || got.Owner != other || got.Epoch != 2 {
		t.Errorf("b ran %v; run %+v; want the other process's run left as it was", nextRan, got)
	}
	if !reflect.DeepEqual(states(got), []activity.State{activity.Started, activity.Pending}) || got.Activities[0].Output != nil {
		t.Errorf("activities = %+v; want a still started, without output", got.Activities)
	}
	if n := r.count("SELECT count(*) FROM workflow_lock WHERE run_id = ?", string(run.ID)); n != 1 {
		t.Error("the lost run's lock was released")
	}
}

func TestTheCallerIsRestoredBeforeEachActivity(t *testing.T) {
	agent := actor.Actor{Kind: actor.Agent, Task: "P", TaskID: string(qidtest.ID[qid.Task](9)), Pane: "%3",
		Scope: actor.Scope{Tasks: []string{"at start"}}}
	scope := actor.Scope{Tasks: []string{"first"}}
	var seen []actor.Actor
	see := func(ctx context.Context, _ activity.Call) (any, error) {
		a, _ := actor.From(ctx)
		seen = append(seen, a)
		return nil, nil
	}
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": {Kind: activity.Local, Do: func(ctx context.Context, c activity.Call) (any, error) {
			_, err := see(ctx, c)
			scope = actor.Scope{Tasks: []string{"second"}, Worktrees: []string{"w"}}
			return nil, err
		}},
		"b": checked(see),
	}})
	var asked []actor.Actor
	r.o.Scope = func(q sqlite.Tx, a actor.Actor) (actor.Scope, error) {
		asked = append(asked, a)
		return scope, nil
	}
	start := func(makes bool) Run {
		t.Helper()
		run, err := r.engine().Start(actor.With(context.Background(), agent),
			Begin{Workflow: "test", Plan: steps("a", "b"), LockKey: key, TaskID: qid.Qid(key), Task: "T", MakesTask: makes})
		if err != nil {
			t.Fatal(err)
		}
		return run
	}

	// Executed by a process whose own caller is the user: each activity
	// still runs as the agent that started the run.
	run := start(false)
	if _, err := r.engine().Execute(actor.With(context.Background(), user), run.ID, nil); err != nil {
		t.Fatal(err)
	}
	bare := agent
	bare.Scope = actor.Scope{}
	first, second := bare, bare
	first.Scope = actor.Scope{Tasks: []string{"first"}}
	second.Scope = actor.Scope{Tasks: []string{"second"}, Worktrees: []string{"w"}}
	if want := []actor.Actor{first, second}; !reflect.DeepEqual(seen, want) {
		t.Errorf("activities saw %+v\nwant %+v", seen, want)
	}
	for _, a := range asked {
		if !reflect.DeepEqual(a, bare) {
			t.Errorf("Scope was asked for %+v, want the stored caller %+v", a, bare)
		}
	}

	// A run that makes its task has it in scope from the first activity.
	seen, scope = nil, actor.Scope{}
	run = start(true)
	if _, err := r.execute(run.ID); err != nil {
		t.Fatal(err)
	}
	for _, a := range seen {
		if !a.Scope.HasTask(key) {
			t.Errorf("an activity of a run making %s saw scope %+v, without it", key, a.Scope)
		}
	}
}

func TestAnUnknownVersionParks(t *testing.T) {
	ran := false
	act := map[string]activity.Def{"a": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { ran = true; return nil, nil }}}
	r := newRig(t, Workflow{Name: "test", Version: 2, Activities: act})
	run := r.start("test", steps("a"))
	r.reg = NewRegistry(Workflow{Name: "test", Version: 1, Activities: act})

	got, err := r.execute(run.ID)
	var p *ParkedError
	if !errors.As(err, &p) || got.State != Parked || got.Reason != "this build has no test v2" {
		t.Fatalf("Execute = %v, run %s (%q); want parked: this build has no test v2", err, got.State, got.Reason)
	}
	if ran || r.count("SELECT count(*) FROM workflow_lock") != 1 {
		t.Errorf("a ran %v; want nothing run and the lock kept", ran)
	}
}

func TestAnEndDeletesRunsEndedThirtyDaysAgo(t *testing.T) {
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, nil }},
	}})
	old, recent := newRun(7, 0), newRun(8, 0)
	old.State, old.EndedAt = Completed, at.Add(-31*24*time.Hour)
	recent.State, recent.EndedAt = Failed, at.Add(-29*24*time.Hour)
	insert(t, r.st, old, recent)
	run := r.start("test", steps("a"))

	if _, err := r.execute(run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := Get(r.st.DB, old.ID); errs.CodeOf(err) != errs.NotFound {
		t.Errorf("the run ended 31 days ago: %v, want it gone", err)
	}
	if _, err := Get(r.st.DB, recent.ID); err != nil {
		t.Errorf("the run ended 29 days ago: %v, want it kept", err)
	}
}

// Interrupted is a running (or undoing) run with no live owner. A parked
// run isn't, and an owner ps can't check counts as live.
func TestInterrupted(t *testing.T) {
	alive := func(o Owner) (bool, error) {
		if o == other {
			return false, errors.New("ps failed")
		}
		return o == self, nil
	}
	for _, c := range []struct {
		state State
		owner Owner
		want  bool
	}{
		{Running, Owner{}, true},
		{Running, Owner{PID: 3, Started: "gone"}, true},
		{Undoing, Owner{PID: 3, Started: "gone"}, true},
		{Running, self, false},
		{Running, other, false},
		{Parked, Owner{}, false},
		{Completed, Owner{}, false},
	} {
		if got := Interrupted(Run{State: c.state, Owner: c.owner}, alive); got != c.want {
			t.Errorf("Interrupted(%s, owner %+v) = %v, want %v", c.state, c.owner, got, c.want)
		}
	}
}

func TestRegistryKeepsEveryVersion(t *testing.T) {
	v1, v3 := Workflow{Name: "add", Version: 1}, Workflow{Name: "add", Version: 3}
	reg := NewRegistry(v3, v1, Workflow{Name: "remove", Version: 1})
	if w, ok := reg.Get("add", 1); !ok || w.Version != 1 {
		t.Errorf("Get(add, 1) = %+v, %v", w, ok)
	}
	if _, ok := reg.Get("add", 2); ok {
		t.Error("Get(add, 2) found a version the registry hasn't")
	}
	if w, ok := reg.Latest("add"); !ok || w.Version != 3 {
		t.Errorf("Latest(add) = %+v, %v; want v3", w, ok)
	}
	if _, ok := reg.Latest("archive"); ok {
		t.Error("Latest(archive) found a workflow the registry hasn't")
	}
}

// An owner written without its start time would look stopped to every
// other process (process.Alive), so an engine without one claims nothing.
func TestAnEngineWithoutAStartTimeClaimsNothing(t *testing.T) {
	ran := false
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { ran = true; return nil, nil }},
	}})
	run := r.start("test", steps("a"))
	r.o.Self = Owner{PID: 1001}

	if _, err := r.execute(run.ID); errs.CodeOf(err) != errs.Internal || err.Error() != "the engine has no pid and start time to own a run as" {
		t.Errorf("Execute = %v, want the internal error", err)
	}
	if got := r.get(run.ID); ran || got.Epoch != 0 || got.Owner != self {
		t.Errorf("ran %v, epoch %d, owner %+v; want the run untouched", ran, got.Epoch, got.Owner)
	}
}

// A claim never takes an ended run, even one that read it as parked at
// the same epoch.
func TestAClaimNeverTakesAnEndedRun(t *testing.T) {
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, nil }},
	}})
	run := r.start("test", steps("a"))
	r.sql("UPDATE workflow_run SET state = 'failed', ended_at = ? WHERE id = ?", sqlite.Stamp(at), string(run.ID))
	tx, err := r.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if ok, err := claim(tx, run.ID, 0, self, Running, at); ok || err != nil {
		t.Errorf("claim(an ended run at its epoch) = %v, %v; want false", ok, err)
	}
}

// A claim and an abandon race for one parked run. Whichever wins, the run
// ends once, in a state that agrees with its ended_at and its lock, and
// is never running again once ended.
func TestAClaimRacingAnAbandonLeavesOneEnd(t *testing.T) {
	for i := range 20 {
		nop := func(context.Context, activity.Call) (any, error) { return nil, nil }
		r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
			"p": {Kind: activity.Local, Do: nop}, "a": {Kind: activity.Local, Do: nop},
		}})
		r.o.Alive = func(Owner) (bool, error) { return false, nil }
		plan := steps("p", "a")
		plan.Pivot = "p" // abandon is only for a run past its pivot
		run := r.start("test", plan)
		r.sql("UPDATE workflow_activity SET state = 'done' WHERE run_id = ? AND seq = 1", string(run.ID))
		r.sql("UPDATE workflow_run SET state = 'parked', reason = 'stopped' WHERE id = ?", string(run.ID))
		one := r.engine()
		r.o.Self = other
		two := r.engine()

		var wg sync.WaitGroup
		var execErr, abandonErr error
		wg.Add(2)
		go func() { defer wg.Done(); _, execErr = one.Execute(context.Background(), run.ID, nil) }()
		go func() { defer wg.Done(); _, abandonErr = two.Abandon(asUser, run.ID) }()
		wg.Wait()

		got := r.get(run.ID)
		ended := !got.EndedAt.IsZero()
		if ended != (got.State == Completed || got.State == Failed) || (ended && r.lockHeld(run.ID)) {
			t.Fatalf("race %d: run %s, ended %v, lock held %v (Execute %v, Abandon %v); want a consistent end",
				i, got.State, ended, r.lockHeld(run.ID), execErr, abandonErr)
		}
		if execErr == nil && abandonErr == nil {
			t.Fatalf("race %d: both Execute and Abandon succeeded; want one", i)
		}
	}
}

// Start records its process as the run's owner, so a run that has just
// started never reads as interrupted; that process then claims it. An
// engine without its own start time starts nothing.
func TestStartRecordsItsProcessAsTheOwner(t *testing.T) {
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": checked(func(context.Context, activity.Call) (any, error) { return nil, nil })}})
	run := r.start("test", steps("a"))
	if got := r.get(run.ID); got.Owner != self || Interrupted(got, r.o.Alive) {
		t.Errorf("owner %+v, interrupted %v; want this process, not interrupted", got.Owner, Interrupted(got, r.o.Alive))
	}
	r.o.Self = other
	if _, err := r.execute(run.ID); errs.CodeOf(err) != errs.Conflict {
		t.Errorf("another process's Execute = %v, want a conflict while its starter lives", err)
	}

	r.o.Self = Owner{PID: 1001}
	_, err := r.engine().Start(actor.With(context.Background(), user),
		Begin{Workflow: "test", Plan: steps("a"), LockKey: "other", TaskID: "other", Task: "U"})
	if errs.CodeOf(err) != errs.Internal || r.count("SELECT count(*) FROM workflow_run") != 1 {
		t.Errorf("Start with no start time = %v; want an internal error and no row", err)
	}
}

// Release leaves a run this process owns with no owner, so another
// process may claim it: what a hand-off does before it spawns. A run this
// process doesn't own is a conflict, and stays as it is.
func TestReleaseHandsARunOn(t *testing.T) {
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": checked(func(context.Context, activity.Call) (any, error) { return nil, nil })}})
	r.o.Alive = func(o Owner) (bool, error) { return o == self || o == other, nil }
	run := r.start("test", steps("a"))
	r.o.Self = other
	if err := r.engine().Release(run.ID); errs.CodeOf(err) != errs.Conflict || r.get(run.ID).Owner != self {
		t.Errorf("Release by another process = %v, owner %+v; want a conflict, the owner kept", err, r.get(run.ID).Owner)
	}
	r.o.Self = self
	if err := r.engine().Release(run.ID); err != nil {
		t.Fatal(err)
	}
	if got := r.get(run.ID); got.Owner != (Owner{}) || got.State != Running || !r.lockHeld(run.ID) {
		t.Errorf("released, owner %+v, state %s; want unowned, running, the lock held", got.Owner, got.State)
	}
	r.o.Self = other
	if got, err := r.execute(run.ID); err != nil || got.State != Completed {
		t.Errorf("another process's Execute = %v, state %s; want completed", err, got.State)
	}
}

// A local activity's checkpoint and the end of the run carry the epoch
// too: once another process has claimed the run, neither commits.
func TestALocalCheckpointAndTheEndCheckTheEpoch(t *testing.T) {
	take := func(r *rig, id ID) error {
		_, err := r.st.DB.Exec("UPDATE workflow_run SET epoch = epoch + 1, owner_pid = ?, owner_started = ? WHERE id = ?",
			other.PID, other.Started, string(id))
		return err
	}
	t.Run("a local checkpoint", func(t *testing.T) {
		bRan := false
		r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
			"a": checked(nil),
			"b": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { bRan = true; return nil, nil }},
		}})
		run := r.start("test", steps("a", "b"))
		// The caller's scope is worked out before each activity, outside
		// any transaction: before b, another process takes the run.
		scopes := 0
		r.o.Scope = func(sqlite.Tx, actor.Actor) (actor.Scope, error) {
			if scopes++; scopes == 2 {
				return actor.Scope{}, take(r, run.ID)
			}
			return actor.Scope{}, nil
		}
		if _, err := r.execute(run.ID); !errors.Is(err, ErrLostClaim) {
			t.Fatalf("Execute = %v, want ErrLostClaim", err)
		}
		if got := r.get(run.ID); bRan || got.Activities[1].State != activity.Pending || got.Activities[1].Attempts != 0 {
			t.Errorf("b ran %v, b = %+v; want b not run, pending", bRan, got.Activities[1])
		}
	})
	t.Run("the end", func(t *testing.T) {
		r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": checked(nil)}})
		run := r.start("test", steps("a"))
		r.sql("UPDATE workflow_activity SET state = 'done' WHERE run_id = ? AND seq = 1", string(run.ID))
		claimed, err := r.engine().claim(run.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		x := r.engine().newExecution(context.Background(), claimed, nil)
		if err := take(r, run.ID); err != nil {
			t.Fatal(err)
		}
		if err := x.end(Completed, nil, nil); !errors.Is(err, ErrLostClaim) {
			t.Fatalf("end = %v, want ErrLostClaim", err)
		}
		if got := r.get(run.ID); got.State != Running || !got.EndedAt.IsZero() || got.Owner != other || !r.lockHeld(run.ID) {
			t.Errorf("run = %s, ended %v, owner %+v, lock held %v; want the other process's run as it was",
				got.State, got.EndedAt, got.Owner, r.lockHeld(run.ID))
		}
	})
}

// A plan step whose activity has no Do is wisp's bug: Start refuses it
// and writes nothing.
func TestStartRefusesAnActivityWithNoDo(t *testing.T) {
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": {Kind: activity.Local}}})
	_, err := r.engine().Start(asUser, Begin{Workflow: "test", Plan: steps("a"), LockKey: key, TaskID: qid.Qid(key), Task: "T"})
	if errs.CodeOf(err) != errs.Internal || !strings.Contains(err.Error(), "a has no Do") || r.count("SELECT count(*) FROM workflow_run") != 0 {
		t.Errorf("Start = %v; want an internal error naming a, and no row", err)
	}
}

// Every activity's Do, Probe and Undo gets the run's input, as Start
// saved it: a plan that is the same for every run, such as migrate's,
// has no input in its steps' args.
func TestEveryActivityGetsTheRunsInput(t *testing.T) {
	var seen []string
	see := func(what string, c activity.Call) { seen = append(seen, what+" "+string(c.Input)) }
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": {Kind: activity.Checked,
			Do: func(_ context.Context, c activity.Call) (any, error) { see("do a", c); return nil, nil },
			Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
				see("probe a", c)
				return probe.Happened, nil
			},
			Undo: func(_ context.Context, c activity.Call) error { see("undo a", c); return nil }},
		"b": {Kind: activity.Local, Do: func(_ context.Context, c activity.Call) (any, error) {
			see("do b", c)
			return nil, errs.New(errs.Conflict, "b fails")
		}},
	}})
	got, err := r.engine().Start(actor.With(context.Background(), user),
		Begin{Workflow: "test", Plan: steps("a", "b"), LockKey: key, TaskID: qid.Qid(key), Task: "T", Input: map[string]string{"name": "X"}})
	if err != nil {
		t.Fatal(err)
	}
	r.crashed(got, 1)

	if _, err := r.execute(got.ID); errs.CodeOf(err) != errs.Conflict {
		t.Fatalf("Execute = %v, want b's conflict", err)
	}
	in := `{"name":"X"}`
	if want := []string{"probe a " + in, "do b " + in, "undo a " + in}; !reflect.DeepEqual(seen, want) {
		t.Errorf("seen %q\nwant %q", seen, want)
	}
}
