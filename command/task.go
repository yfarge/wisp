package command

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/pane"
	setupruns "wisp/lib/domain-setup/runs"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// setupWindowName is the window a worktree's setup runs in, by
// runs.WindowName.
func setupWindowName(w *task.Worktree) string {
	return setupruns.WindowName(w.RepoName, w.InTask)
}

func isSetupWindow(name string) bool { return pane.IsSetupWindow(name) }

// meetTaskHolder meets the unfinished run that holds the task id, if any
// (meetHolder), through wispd (daemon): its lock key is the task's id. It
// gives the run it met, nil for none; with a nil error, that run is
// finished.
func meetTaskHolder(st *sqlite.Store, id task.ID) (*run.Run, error) {
	unfinished, err := run.Unfinished(st.DB)
	if err != nil {
		return nil, err
	}
	h, ok := unfinished[id.Qid()]
	if !ok {
		return nil, nil
	}
	return &h, meetHolder(context.Background(), h, daemon)
}

// meetHolder is what wisp resume does about h, the unfinished run that
// holds the task it resumes, as wispd's start meets one (Decisions 12
// and 14, F14): a parked h is a *run.ParkedError, and one whose owner
// runs a *run.BusyError. An interrupted one wispd finishes (POST
// RunMeet), as its stored caller, whoever asks, as wispd would as it
// starts. This sends its environment and -v (runCommand): wispd takes the
// run's secret-named variables from it only when this command's caller is
// the run's own. It says so, and follows the run to its end, a signal
// only stopping it following. nil means h is finished: completed, or, cut
// short while it was undone, its undo ended it.
func meetHolder(ctx context.Context, h run.Run, wispd func(context.Context) (*client.Client, error)) error {
	switch {
	case h.State == run.Parked:
		return &run.ParkedError{Run: h, Held: true}
	case !run.Interrupted(h, ownerAlive):
		return &run.BusyError{Holder: h}
	}
	c, err := wispd(ctx)
	if err != nil {
		return err
	}
	sigs := make(chan os.Signal, 4)
	stop := notifySignals(sigs)
	defer stop()
	var s wire.Started
	if err := c.Do(ctx, client.StartBudget, http.MethodPost, wire.RunAction(string(h.ID.Qid()), wire.RunMeet), runCommand(), &s); err != nil {
		return fromWire(err)
	}
	if h.Undo {
		fmt.Fprintf(os.Stderr, "wisp: finishing the undo of the %s of %s first (run %s)\n", h.Workflow, h.Task, h.DisplayID)
	} else {
		fmt.Fprintf(os.Stderr, "wisp: finishing the %s of %s that was cut short (run %s)\n", h.Workflow, h.Task, h.DisplayID)
	}
	for _, l := range s.Lines { // a run that waits its turn says so
		printLine(wire.RunUpdate{Line: l.Text, Stream: l.Stream}, os.Stdout, os.Stderr)
	}
	stopped, werr := watchCommand(ctx, c, s, sigs, os.Stdout, os.Stderr)
	if stopped {
		return werr
	}
	got, err := c.Run(ctx, readBudget, s.ID)
	switch {
	case err != nil:
		return fromWire(err)
	case got.State == string(run.Completed):
		return nil
	case h.Undo && (got.State == string(run.Cancelled) || got.State == string(run.Failed)):
		fmt.Fprintf(os.Stderr, "wisp: the %s of %s is undone; going on\n", h.Workflow, h.Task)
		return nil
	case werr != nil:
		return werr
	}
	return errs.New(errs.Internal, "the %s of %s (run %s) didn't finish: it is %s; wisp workflow show %s",
		h.Workflow, h.Task, h.DisplayID, got.State, h.DisplayID)
}

// ownerAlive reports whether a run's owner still runs. An error is "can't
// tell": the owner counts as live.
func ownerAlive(w run.Owner) (bool, error) { return process.Alive(w.PID, w.Started) }

// writeTaskSettings writes the task folder's .claude/settings.json
// (claude.WriteTaskSettings): the [task] settings and the hook router.
// Anything it can't do is a warning on w.
func writeTaskSettings(cfg taskconfig.Section, folder string, w io.Writer) {
	claudeh.WriteTaskSettings(cfg.Task.Settings, folder, process.Self(), w)
}
