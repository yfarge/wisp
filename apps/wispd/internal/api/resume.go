package api

import (
	"context"
	"errors"
	"net/http"

	"wisp/apps/wispd/internal/compose"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/restore"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/wire"
)

// resumeTask is POST /v1/tasks/resume, wisp resume <task>, and each task
// wisp resume --all restores (Restore), started as every task command is
// (startTask), with resume.Prepare's checks and plan, and the session to
// attach to once the run completes. A run that holds the task, cut
// short, is finished first (plan.Meet), once the start is in time: the
// answer is that run, to follow, Again, and the client asks once more
// once it has ended. A task
// to restore with nothing to run is NoRun; its config's warnings were
// said with the plan.
func (d Deps) resumeTask(w http.ResponseWriter, r *http.Request) {
	var in wire.ResumeTask
	d.startTask(w, r, "resume", &in, &in.RunCommand, nil, func(ctx context.Context, cfg compose.Config, cwd string) (plan, error) {
		p, err := resume.Prepare(ctx, d.Store, compose.ResumeConfig(cfg), resume.Request{Ref: in.Ref, Restore: in.Restore}, cwd)
		if busy, ok := errors.AsType[*run.BusyError](err); ok && run.Interrupted(busy.Holder, d.Alive) {
			h := busy.Holder
			return plan{Meet: &h, Again: true, SaidConfig: in.Restore}, nil
		}
		return plan{Begin: p.Begin, Attach: p.Attach, NoRun: p.NoRun, SaidConfig: in.Restore}, err
	})
}

// restorePlan is GET /v1/restore: wisp resume --all's plan
// (restore.PlanOf), as the caller, with the config's warnings, which the
// client says first. An agent's is refused.
func (d Deps) restorePlan(w http.ResponseWriter, r *http.Request) {
	if d.LoadConfig == nil {
		d.reply(w, nil, errs.New(errs.Internal, "this wispd runs no workflows"))
		return
	}
	cfg, warnings, err := d.LoadConfig()
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	p, err := restore.PlanOf(r.Context(), d.Store, compose.RestoreConfig(cfg), d.Alive)
	if err != nil {
		d.replyAfter(w, configLines(warnings), err)
		return
	}
	out := wire.RestorePlan{Tasks: []wire.RestoreTask{}, Skipped: p.Skipped, Lines: configLines(warnings)}
	for _, t := range p.Tasks {
		out.Tasks = append(out.Tasks, wire.RestoreTask{TaskID: string(t.ID), Task: t.Name})
	}
	d.reply(w, out, nil)
}
