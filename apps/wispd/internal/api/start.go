package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"wisp/apps/wispd/internal/compose"
	"wisp/apps/wispd/internal/runner"
	"wisp/lib/common/errs"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/wire"
)

// plan is what a command's checks planned, for startTask: the run to
// begin, or Resume, a run cut short to finish, and the lines to say
// first, which a refusal says too, and After, once the run completes.
// NoRun is a command with nothing to run, Attach the session its caller
// attaches to once the run completes (wisp add's), and InOwnSession a run
// that stops or closes the caller's own session or window. SaidConfig is
// a command whose config warnings were said already, by an earlier
// request of the same command (wisp migrate's plan): they are logged.
// Follow is a run of the command under way, which holds the task: the
// caller follows it. Again is a Follow the plan's checks finished
// themselves, a run cut short holding the task, whose Lines say so: the
// caller follows it, then asks again. Meet is a run cut short holding
// the task, which wispd finishes first (meet), once the start is in time:
// a Follow, Again, saying so (meetLine). FollowTaken is a command that
// follows such a run too when it meets it only as it starts its own, the
// task's holder.
type plan struct {
	Begin        run.Begin
	Resume       run.ID
	Follow       run.ID
	Again        bool
	Meet         *run.Run
	FollowTaken  bool
	Lines        []wire.Line
	After        []wire.Line
	NoRun        bool
	Attach       string
	InOwnSession bool
	SaidConfig   bool
}

// prepareFunc checks and plans a command as ctx's caller, in the folder
// cwd, with cfg, the config loaded for the request, and ctx's
// environment, the caller's.
type prepareFunc func(ctx context.Context, cfg compose.Config, cwd string) (plan, error)

// startTask is the start of a task command, wisp <name>, that wispd
// runs. It reads the request's body into in, whose RunCommand is rc, and
// loads the config for the request. It checks and plans the command with
// prepare as the caller, in the caller's folder (the Wisp-Cwd header),
// with the caller's environment, its terminal's, for its git and tmux
// reads. A run that holds the task is met as Start meets one
// (runner.Meet): interrupted, wispd resumes it, and the task is busy. It
// starts the run with the caller's environment (runner.Start), or resumes
// the plan's run cut short with the caller's secret-named variables
// (runner.Resume), while its caller still waits (startInTime), and
// answers wire.Started, with the config's warnings (configLines) and then
// the lines prepare said; Queued, saying so, when the run waits its turn
// (waiting). A refusal
// says the same lines before its error (replyAfter), but a refusal of the
// request's own words, a bad name or no repo, says no config warnings
// (beforeConfig). A plan with NoRun
// starts nothing, and answers its lines. An InOwnSession run's caller
// leaves it to wispd, unwatched: the last line says it goes on there. A
// plan's run to Follow, or one under way it meets as it starts its own
// (FollowTaken), is answered Following, saying so: the caller follows
// that run, which it didn't start; Again too, when the plan finished it.
func (d Deps) startTask(w http.ResponseWriter, r *http.Request, name string, in any, rc *wire.RunCommand, prepare prepareFunc) {
	begun := time.Now()
	if err := json.NewDecoder(r.Body).Decode(in); err != nil {
		d.reply(w, nil, errs.New(errs.Usage, "reading the %s: %v", name, err))
		return
	}
	if d.Runner == nil || d.LoadConfig == nil {
		d.reply(w, nil, errs.New(errs.Internal, "this wispd runs no workflows"))
		return
	}
	cfg, warnings, err := d.LoadConfig()
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	ctx := stdio.WithEnv(r.Context(), rc.Env)
	cmd := runner.Command{Config: cfg, Verbose: rc.Verbose}
	p, err := prepare(ctx, cfg, r.Header.Get(wire.HeaderCwd))
	if busy, ok := errors.AsType[*run.BusyError](err); ok {
		err = d.Runner.Meet(ctx, busy.Holder, cmd)
	}
	lines := append(configLines(warnings), p.Lines...)
	if p.SaidConfig {
		d.logWarnings(warnings)
		lines = p.Lines
	}
	if err != nil {
		if beforeConfig(err) {
			d.logWarnings(warnings)
			lines = p.Lines
		}
		d.replyAfter(w, lines, err)
		return
	}
	if p.NoRun {
		d.wake()
		d.reply(w, wire.Started{Lines: lines, NoRun: true}, nil)
		return
	}
	if err := d.startInTime(r, begun, "wisp "+name); err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	id, err := p.Resume, error(nil)
	following := p.Follow != ""
	workflow := name
	switch {
	case p.Meet != nil:
		cmd.Env = rc.Env
		var got run.Run
		if got, err = d.meet(ctx, *p.Meet, cmd); err == nil {
			id, following, workflow = got.ID, true, p.Meet.Workflow
			lines = append(lines, meetLine(*p.Meet))
		}
	case following:
		id = p.Follow
	case id != "":
		cmd.Env = rc.Env
		_, err = d.Runner.Resume(ctx, id, cmd)
	default:
		p.Begin.Env = rc.Env
		id, err = d.Runner.Start(r.Context(), p.Begin, cmd)
	}
	if h := d.taken(err, id, name); h != "" && p.FollowTaken {
		id, err, following = h, nil, true
	}
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	if following {
		if !p.Again {
			lines = append(lines, d.followLine(id))
		}
		p.After, p.InOwnSession = nil, false
	}
	queued, waiting := d.waiting(id, workflow)
	started := wire.Started{ID: string(id.Qid()), DisplayID: id.DisplayID(), Lines: append(lines, waiting...), After: p.After,
		Attach: p.Attach, InOwnSession: p.InOwnSession, Queued: queued, Following: following, Again: p.Again,
		Undoing: p.Meet != nil && metUndoing(*p.Meet)}
	if p.InOwnSession {
		started.Lines = append(started.Lines, lineOn("wisp: "+name+" goes on in wispd: wisp workflow show "+id.DisplayID(), false))
	}
	d.reply(w, started, nil)
}

// beforeConfig reports whether err refuses what the request itself says,
// which wisp checked before it read the config: a name a task can't have
// (task.InvalidNameError), or an add naming no repos from a folder in no
// repo (add.ErrNoRepo). Its refusal says no config warnings before it, as
// it never did (Decision 18); they are logged.
func beforeConfig(err error) bool {
	_, invalid := errors.AsType[*task.InvalidNameError](err)
	return invalid || errors.Is(err, add.ErrNoRepo)
}

// meetLine says wispd finishes x, the run cut short that holds the task
// (plan.Meet): its undo first, when it was being undone.
func meetLine(x run.Run) wire.Line {
	if metUndoing(x) {
		return lineOn(fmt.Sprintf("wisp: finishing the undo of the %s of %s first (run %s)", x.Workflow, x.Task, x.DisplayID), false)
	}
	return lineOn(fmt.Sprintf("wisp: finishing the %s of %s that was cut short (run %s)", x.Workflow, x.Task, x.DisplayID), false)
}

// metUndoing reports whether x, a run a start meets, was being undone.
func metUndoing(x run.Run) bool { return x.Undo || x.State == run.Undoing }

// prepareLine is a line a workflow's Prepare says: add.Line, remove.Line,
// rename.Line and migrate.Line.
type prepareLine = struct {
	Text   string
	Stdout bool
}

// linesOf are the lines a workflow's Prepare said, each on its stream.
func linesOf[L ~prepareLine](ls []L) []wire.Line {
	out := make([]wire.Line, 0, len(ls))
	for _, l := range ls {
		pl := prepareLine(l)
		out = append(out, lineOn(pl.Text, pl.Stdout))
	}
	return out
}

// taken is the run of the workflow name under way that err, a start's or
// a resume's of the run id, met: the task's holder, a run of name that
// this wispd has (runner.Runs) or a live process runs, or the run id
// itself, which this wispd has already. "" for none.
func (d Deps) taken(err error, id run.ID, name string) run.ID {
	if err == nil {
		return ""
	}
	if busy, ok := errors.AsType[*run.BusyError](err); ok {
		if h := busy.Holder; h.Workflow == name && d.going(h) {
			return h.ID
		}
		return ""
	}
	if id != "" && errs.CodeOf(err) == errs.Conflict && d.Runner.Runs(id) {
		return id
	}
	return ""
}

// going reports whether the run r is under way: this wispd has it
// (runner.Runs), executing or queued, or a live process runs it.
func (d Deps) going(r run.Run) bool {
	if d.Runner != nil && d.Runner.Runs(r.ID) {
		return true
	}
	return (r.State == run.Running || r.State == run.Undoing) && !run.Interrupted(r, d.Alive)
}

// followLine says the caller follows the run id, under way.
func (d Deps) followLine(id run.ID) wire.Line {
	got, err := run.Get(d.Store.DB, id)
	if err != nil {
		return lineOn("wisp: run "+id.DisplayID()+" is under way; following it", false)
	}
	return lineOn(fmt.Sprintf("wisp: the %s of %s is under way (run %s); following it", got.Workflow, got.Task, got.DisplayID), false)
}

// waiting reports whether the run id waits its turn (runner.Queued), as
// one migrate run waits for another's, and the line that says so.
func (d Deps) waiting(id run.ID, workflow string) (bool, []wire.Line) {
	if !d.Runner.Queued(id) {
		return false, nil
	}
	return true, []wire.Line{lineOn("wisp: waiting for wisp "+workflow, false)}
}

// configLines are the config's warnings, each a line on stderr, as a
// command that read config.toml itself said them.
func configLines(warnings []string) []wire.Line {
	lines := make([]wire.Line, 0, len(warnings))
	for _, w := range warnings {
		lines = append(lines, lineOn(w, false))
	}
	return lines
}

// lineOn is text as a line on stdout, or else stderr.
func lineOn(text string, stdout bool) wire.Line {
	if stdout {
		return wire.Line{Text: text, Stream: wire.StreamOut}
	}
	return wire.Line{Text: text, Stream: wire.StreamErr}
}

// startInTime is nil while a command that wispd began reading at begun
// may still start its run: within StartWithin (wire.StartWithin when 0),
// its caller still waiting. Past that its client may have given up, so
// wispd starts nothing, and says so: the client waits longer
// (client.StartBudget), and has the error.
func (d Deps) startInTime(r *http.Request, begun time.Time, command string) error {
	limit := d.StartWithin
	if limit == 0 {
		limit = wire.StartWithin
	}
	if r.Context().Err() != nil || time.Since(begun) > limit {
		return errs.New(errs.Internal, "%s's checks took longer than %s, so wispd started nothing: run it again", command, limit)
	}
	return nil
}

// replyAfter answers err, with lines, the config's warnings and what the
// command's checks said, said before it, as the command said them before
// its own error.
func (d Deps) replyAfter(w http.ResponseWriter, lines []wire.Line, err error) {
	err = d.Store.Explain(err)
	code := errs.CodeOf(err)
	writeJSON(w, statusOf(code), wire.Error{Code: string(code), Message: err.Error(), Lines: lines})
}
