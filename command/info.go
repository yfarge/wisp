package command

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
)

const infoUsage = "usage: wisp info [<task>[/<repo>]]"

// RunInfo is `wisp info [<task>[/<repo>]]`: what the picker leaves out, for
// a task, or one of its worktrees. It shows records from the old layout
// too. It gathers everything first, as list does, so a database that fails
// part-way prints nothing but the error (Decisions 14, 16).
func RunInfo(args []string) error {
	if len(args) > 1 {
		return errs.UsageText(infoUsage)
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	name := ""
	if len(args) == 1 {
		name = args[0]
	}
	t, err := lookupTarget(st, cfg, name)
	if err != nil {
		return err
	}
	f, err := composer(st, cfg).Gather(context.Background())
	if err != nil {
		return errs.New(errs.Internal, "reading %s: %w", t.Name(), err)
	}
	it, err := infoItem(view.Assemble(f, time.Now()), t)
	if err != nil {
		return err
	}
	only := ""
	if t.Worktree != nil {
		only = string(t.Worktree.ID)
	}
	printInfo(os.Stdout, it, only)
	return nil
}

// infoItem is the Item of t's task. lookupTarget found t before Gather
// read items, so its task, or the worktree it names, may have been removed
// in between: then it isn't found, as lookupTarget says. wispd's GET
// /v1/tasks/{ref} has the same check (apps/wispd/internal/api's infoItem);
// this one goes once wisp info reads through wispd.
func infoItem(items []view.Item, t target) (view.Item, error) {
	for _, it := range items {
		if it.ID != string(t.Task.ID) {
			continue
		}
		if t.Worktree != nil && !slices.ContainsFunc(it.Repos, func(r view.RepoRow) bool { return r.ID == string(t.Worktree.ID) }) {
			return view.Item{}, errs.New(errs.NotFound, "%s has no %s worktree", t.Task.Name, t.Worktree.RepoName)
		}
		return it, nil
	}
	return view.Item{}, errs.New(errs.NotFound, "no task called %s", t.Task.Name)
}

// printInfo writes info's rows for it; only, when not empty, names the
// one worktree (its RepoRow.ID) to show.
func printInfo(out io.Writer, it view.Item, only string) {
	row := func(k, v string) { fmt.Fprintf(out, "%-10s %s\n", k, v) }
	repos, oldLayout := it.Repos, it.OldLayout
	if only != "" {
		repos, oldLayout = nil, false
		for _, r := range it.Repos {
			if r.ID == only {
				repos, oldLayout = []view.RepoRow{r}, r.OldLayout
				row("worktree", r.Address)
			}
		}
	}
	row("task", it.Name)
	if it.Outcome != "" {
		row("about", it.Outcome)
	}
	if it.DoneReason != "" {
		row("done", fmt.Sprintf("%s (marked %s)", it.DoneReason, it.DoneAt.Local().Format("Jan 2 15:04")))
	}
	if it.Parent != "" {
		row("parent", it.Parent)
	}
	for _, n := range it.SubTasks {
		row("sub task", n)
	}
	if it.Folder != "" {
		row("folder", it.Folder)
	}
	row("number", numberLine(it.Number, it.PortFirst, it.PortLast))
	var state []string
	if it.Archived {
		state = append(state, "archived")
	}
	if oldLayout {
		state = append(state, "old layout (wisp migrate moves it)")
	}
	if len(state) > 0 {
		row("state", strings.Join(state, ", "))
	}
	if it.Run.State != "" {
		row("run", runLine(it.Run))
	}

	if it.Live {
		windows := make([]string, len(it.Windows))
		for i, w := range it.Windows {
			windows[i] = strconv.Itoa(w.Index) + ":" + w.Name
		}
		row("session", it.Session+" (running)")
		row("windows", strings.Join(windows, "  "))
	} else {
		row("session", it.Session+" (not running)")
	}

	for _, r := range repos {
		fmt.Fprintln(out)
		row("repo", r.Repo+" ("+r.RepoURL+")")
		row("path", r.Path)
		row("branch", r.Branch)
		row("created", r.Created.Local().Format("Jan 2 2006 15:04"))
		if r.Gone {
			row("state", "worktree missing")
		}
		row("setup", setupLine(r.Setup))
		if r.Setup.State != setupruns.NotRun.String() {
			row("setup log", r.Setup.Log)
		}
	}

	if len(it.Agents) > 0 {
		fmt.Fprintln(out)
	}
	for _, a := range it.Agents {
		line := fmt.Sprintf("%s %s in %s", a.Harness, status.Describe(status.Status(a.Status), a.Reason), a.TmuxPane)
		if a.Title != "" {
			line += ": " + a.Title
		}
		row("agent", line)
	}
}

// runLine is info's run row (Decision 28): the workflow, where it stands,
// the activity it is at, why it parked (on one line), and how to see it.
func runLine(r view.RunRow) string {
	line := r.Workflow + " " + r.State + " at " + r.Activity
	if r.Reason != "" {
		line += ": " + oneLineText(r.Reason)
	}
	return line + "; wisp workflow show " + r.DisplayID
}

// setupLine is info's setup row: where a worktree's setup stands, as the
// picker says it, and whether a lockfile changed since it last succeeded.
func setupLine(s view.SetupRow) string {
	started := s.StartedAt.Local().Format("Jan 2 15:04:05")
	took := s.FinishedAt.Sub(s.StartedAt).Round(time.Second)
	ended := s.FinishedAt.Local().Format("Jan 2 15:04")
	var line string
	switch s.State {
	case setupruns.NotRun.String():
		return "never run by wisp"
	case setupruns.Running.String():
		line = "running since " + started
	case setupruns.Died.String():
		line = "ended without finishing (started " + started + ")"
	case setupruns.Succeeded.String():
		line = fmt.Sprintf("ok in %s, %s", took, ended)
	default:
		line = fmt.Sprintf("failed (exit %d) after %s, %s", s.ExitCode, took, ended)
	}
	if s.Stale {
		line += "; stale (a lockfile changed since)"
	}
	return line
}

// numberLine shows a task's number with its port block, first to last.
func numberLine(n, first, last int) string {
	if n == 0 {
		return "none yet (given at first setup)"
	}
	return fmt.Sprintf("%d, ports %d–%d", n, first, last)
}
