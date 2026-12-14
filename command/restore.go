package command

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"wisp/config"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

var shells = map[string]bool{"zsh": true, "bash": true, "sh": true, "fish": true, "-zsh": true, "-bash": true}

// processes lists every process with its parent, state and arguments:
// none when ps fails.
func processes() []snapshot.Proc {
	procs, _ := snapshot.Procs()
	return procs
}

// captureSnapshots saves each running wisp session's snapshot when it
// changed, and marks stopped the sessions this tmux server lost
// (snapshot.Capturer), reading the pane tags as the CLI does.
func captureSnapshots(st *sqlite.Store, procs []snapshot.Proc) {
	cliCapturer(st).Capture(st, procs)
}

// cliCapturer is snapshot's Capturer over st, reading the pane tags as
// the CLI does.
func cliCapturer(st *sqlite.Store) snapshot.Capturer {
	return snapshot.Capturer{
		Resolve: func(p tmux.Pane) (tmux.Pane, error) { return resolveTags(st, p) },
		Register: func(tmuxPane string) (string, error) {
			p, err := registerPane(st, tmuxPane)
			return p.WsPane, err
		},
		Logf: hookLogf,
	}
}

// RunSnapshot is `wisp snapshot`, which tmux hooks run when windows and
// panes come, go or are renamed. Agents may run it: it only records what
// tmux shows. Stage 7's caller check scopes it.
func RunSnapshot(args []string) error {
	st, err := quietStore()
	if err != nil {
		return nil // a background command: it has no one to tell
	}
	defer st.Close()
	captureSnapshots(st, processes())
	return nil
}

const setResumeUsage = "usage: wisp pane set-resume [--pid <owner>] [--cwd <dir>] -- <command…>\n       wisp pane set-resume --clear"

// setResume is `wisp pane set-resume [--pid <owner>] [--cwd <dir>] -- <command…>`
// and `wisp pane set-resume --clear`, for agents to record their own resume
// command, in tmux pane target, read with read. It posts the command to
// wispd through r (rerr when r can't be had), with the agent's process:
// --pid, or the agent among this command's parents. It reports wispd's
// error, and spools the command when wispd doesn't answer.
func setResume(r hookReach, rerr error, target string, args []string, read func(target string) (tmux.Pane, error)) error {
	usage := errs.UsageText(setResumeUsage)
	clear := false
	owner := 0
	cwd, _ := os.Getwd()
	var cmd []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--clear":
			clear = true
		case "--pid", "--cwd":
			if i+1 >= len(args) {
				return usage
			}
			if args[i] == "--pid" {
				n, err := strconv.Atoi(args[i+1])
				if err != nil {
					return usage
				}
				owner = n
			} else {
				cwd = args[i+1]
			}
			i++
		case "--":
			cmd = args[i+1:]
			i = len(args)
		default:
			return usage
		}
	}
	if target == "" {
		// No --pane here: without --pid the owner is found from the
		// processes above this one, so set-resume runs inside the agent's pane.
		return errs.New(errs.NotFound, "not in a tmux pane (no $TMUX_PANE); run set-resume from the agent's pane")
	}
	if !clear && len(cmd) == 0 {
		return usage
	}
	if rerr != nil {
		return rerr
	}
	p, err := read(target)
	if err != nil {
		return err
	}
	if p.WsSession == "" {
		return nil // not a wisp session
	}
	if clear {
		return r.postPane(wire.EventPaneSetResume, wire.PaneHook{Clear: true}, p, nil, cwd)
	}
	if owner == 0 {
		owner, _ = claudeh.AgentArgs(os.Getppid(), p.PID, processes()) // the agent that ran this command
	}
	return r.postPane(wire.EventPaneSetResume, wire.PaneHook{Command: cmd}, p, hookOwner(owner, nil), cwd)
}

// resumeDeps is resume's Deps for wisp's command: its tmux stand-ins
// (listPanes, setPaneTag) and hook.log for what fails along the way.
func resumeDeps(st *sqlite.Store, cfg *config.Config) resume.Deps {
	d := resume.Deps{Store: st, Exe: process.Self(), Logf: hookLogf,
		ListPanes: func() ([]tmux.Pane, error) { return listPanes() }, SetPaneTag: setPaneTag}
	if cfg != nil {
		s := cfg.Sections()
		d.Config = resume.Config{Repo: s.Repo, Session: s.Session, Agent: s.Agent}
	}
	return d
}

// loadRecords reads every resume record of the given sessions
// (resume.Deps.Records).
func loadRecords(st *sqlite.Store, sessionIDs []string) map[string]*agent.Record {
	return resumeDeps(st, nil).Records(sessionIDs)
}

// liveTest is resume.Deps.LiveTest: whether a recorded pane is live now.
func liveTest(st *sqlite.Store) func(agent.Resume) bool { return resumeDeps(st, nil).LiveTest() }

// buildSession creates a task's session that isn't running
// (resume.Rebuild). Agents are returned, not started.
func buildSession(st *sqlite.Store, cfg *config.Config, members []*task.Worktree, snap *snapshot.Snapshot, recs map[string]*agent.Record) ([]agent.ToStart, error) {
	return resume.Rebuild(context.Background(), resumeDeps(st, cfg), members, snap, recs)
}

// startAgents starts agents (agent.Starts), and adds what it did to sum.
func startAgents(starts []agent.ToStart, sum *summary, send func(tmuxPane, line string) error) {
	got := agent.Starts(context.Background(), starts, process.Self(), send)
	sum.resumed += got.Resumed
	sum.fresh = append(sum.fresh, got.Fresh...)
	sum.problems = append(sum.problems, got.Problems...)
}

// summary counts what a restore did.
type summary struct {
	sessions, resumed int
	fresh             []string
	skipped           []string // not built
	problems          []string // built, but something failed along the way
}

func (s summary) String() string {
	out := fmt.Sprintf("%d %s, %d %s resumed", s.sessions, plural(s.sessions, "session", "sessions"), s.resumed, plural(s.resumed, "agent", "agents"))
	if n := len(s.fresh); n > 0 {
		out += fmt.Sprintf(", %d started fresh (%s)", n, strings.Join(s.fresh, "; "))
	}
	if len(s.skipped) > 0 {
		out += "\nskipped: " + strings.Join(s.skipped, "; ")
	}
	if len(s.problems) > 0 {
		out += "\nproblems: " + strings.Join(s.problems, "; ")
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// RunWatchAgent is `wisp _watch-agent <pane id> <%N> <fresh command>`.
// Agents may run it: it only watches a pane wisp restored, and records
// what its agent does. Stage 7's caller check scopes it.
func RunWatchAgent(args []string) error {
	if len(args) != 3 {
		return errs.Quiet(errs.Usage)
	}
	foreground := func() (string, error) {
		return tmux.DisplayMessage(args[1], "#{pane_current_command}")
	}
	if !resumeFailed(foreground, time.Now, time.Sleep) {
		return nil
	}
	st, err := quietStore()
	if err != nil {
		return nil // a background command: it has no one to tell
	}
	defer st.Close()
	markResumeFailed(st, args[0], args[1], args[2])
	return nil
}

// markResumeFailed marks a pane's restore failed, unless its agent was
// re-recorded since, and starts fresh in it when there's a fresh command.
// arg is the pane id _watch-agent was given, a display id when a build from
// before migration 16 started it.
func markResumeFailed(st *sqlite.Store, arg, tmuxPane, fresh string) {
	paneID, err := paneArg(st, arg)
	if err != nil || paneID == "" {
		return // it's gone
	}
	if r, _ := agent.GetResume(st, pane.ID(paneID)); r.RestoreState != agent.RestoreTried {
		return // re-recorded since: the resume worked
	}
	logErr("marking the restore failed", agent.MarkRestore(st, pane.ID(paneID), agent.RestoreFailed))
	if fresh != "" {
		logErr("starting a fresh agent", runIn(tmuxPane, claudeh.StartCommand(context.Background(), fresh, process.Self())))
	}
}

const (
	// agentStartLimit is how long a resumed agent may take to start: on
	// resume --all, dozens of shells start at once.
	agentStartLimit = 30 * time.Second
	// agentGrace: a resumed agent back at the shell this soon failed.
	agentGrace = 2 * time.Second
	watchEvery = 200 * time.Millisecond
)

// resumeFailed watches a pane whose agent's resume command was just typed.
// The agent failed when it never leaves the shell within agentStartLimit,
// or is back at the shell within agentGrace of starting; either way the
// pane is at a shell then. foreground reads the pane's foreground command;
// an error means the pane is gone.
func resumeFailed(foreground func() (string, error), now func() time.Time, sleep func(time.Duration)) bool {
	atShell := func() (shell, gone bool) {
		cur, err := foreground()
		return err == nil && shells[cur], err != nil
	}

	deadline := now().Add(agentStartLimit)
	for {
		shell, gone := atShell()
		if gone {
			return false
		}
		if !shell {
			break // the agent started
		}
		if now().After(deadline) {
			return true // it never started, or exited before it was seen
		}
		sleep(watchEvery)
	}

	deadline = now().Add(agentGrace)
	for now().Before(deadline) {
		sleep(watchEvery)
		shell, gone := atShell()
		if gone {
			return false
		}
		if shell {
			return true
		}
	}
	return false
}

// restorable lists the sessions that were running when tmux died: they
// have a snapshot from the server that died last, weren't stopped or
// archived, and aren't running now.
func restorable(st *sqlite.Store) (map[qid.Qid]snapshot.Snapshot, map[string][]*task.Worktree, []string) {
	sessions, _ := session.All(st)
	saved, _ := snapshot.All(st)
	current, _ := tmux.DisplayMessage("", "#{start_time}")
	lastDead := snapshot.LastDeadServer(saved, current)
	all, _ := task.List(st)
	byTask := map[task.ID][]*task.Worktree{}
	for _, w := range all {
		byTask[w.TaskID] = append(byTask[w.TaskID], w)
	}
	snaps := map[qid.Qid]snapshot.Snapshot{}
	ws := map[string][]*task.Worktree{}
	var skipped []string
	for _, s := range sessions {
		snap, ok := saved[s.ID]
		listed := byTask[task.ID(s.ID)]
		if !ok || s.Stopped || snap.Server != lastDead || len(listed) == 0 || task.Archived(worktreeRows(listed)) {
			continue
		}
		w := listed[0] // any of them: they share the task's session name
		if tmux.SessionExists(s.Name) || tmux.SessionWithID(string(s.ID)) != "" {
			continue // running, perhaps under a name you gave it in tmux
		}
		members, _ := task.Members(st, task.ID(s.ID))
		if gone := goneWorktrees(members); gone != "" {
			skipped = append(skipped, w.SessionName()+": worktree gone ("+gone+")")
			continue
		}
		snaps[s.ID] = snap
		ws[string(s.ID)] = members
	}
	return snaps, ws, skipped
}

// resumeAll is `wisp resume --all`: it rebuilds the sessions running when
// tmux died, most recently active first, starts their agents a few at a
// time, switches to the latest and prints a summary.
func resumeAll(noAttach bool) error {
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	held := settleRestorable(st)
	snaps, ws, skipped := restorable(st)
	// A task a parked or busy run holds is skipped (Decision 29).
	for _, sid := range slices.Sorted(maps.Keys(held)) {
		if _, ok := ws[sid]; ok {
			skipped = append(skipped, held[sid])
			delete(snaps, qid.Qid(sid))
			delete(ws, sid)
		}
	}
	// Records from the old layout come back once wisp migrate moves them.
	var old []string
	for sid, members := range ws {
		if err := refuseOldLayout(cfg, target{Task: &task.Task{Name: members[0].SessionName()}, Members: members}); err != nil {
			old = append(old, err.Error())
			delete(snaps, qid.Qid(sid))
			delete(ws, sid)
		}
	}
	sort.Strings(old)
	skipped = append(skipped, old...)
	sum := summary{skipped: skipped}
	if len(snaps) == 0 {
		fmt.Println("wisp: no sessions to restore")
		if len(skipped) > 0 {
			fmt.Println(sum)
		}
		return nil
	}
	var order []string
	for _, sid := range snapshot.Order(snaps) {
		order = append(order, string(sid))
	}
	recs := loadRecords(st, order)
	var starts []agent.ToStart
	for _, sid := range order {
		members := ws[sid]
		snap := snaps[qid.Qid(sid)]
		s, err := buildSession(st, cfg, members, &snap, recs)
		starts = append(starts, s...)
		switch name := members[0].SessionName(); {
		case err != nil && !tmux.SessionExists(name):
			sum.skipped = append(sum.skipped, name+": "+err.Error())
		case err != nil:
			sum.sessions++
			sum.problems = append(sum.problems, name+": "+err.Error())
		default:
			sum.sessions++
		}
	}
	startAgents(starts, &sum, runIn)
	fmt.Println("wisp:", sum)
	if noAttach {
		return nil
	}
	first := firstRestored(order, ws)
	if first == "" {
		return nil
	}
	if err := tmux.AttachOrSwitch(first); err != nil {
		return errs.New(errs.Internal, "failed to attach to tmux session: %w", err)
	}
	return nil
}

// settleRestorable meets the run that holds each task resume --all would
// restore (meetTaskHolder), as the user: one cut short is finished first,
// which may change what is restorable. It gives, by task, why a task a
// parked or busy run holds is skipped.
func settleRestorable(st *sqlite.Store) map[string]string {
	_, ws, _ := restorable(st)
	by := currentActor(st)
	held := map[string]string{}
	for sid, members := range ws {
		if _, err := meetTaskHolder(st, by, task.ID(sid)); err != nil {
			held[sid] = skipLine(members[0].SessionName(), err)
		}
	}
	return held
}

// skipLine says why a task is skipped. The busy, parked and conflict
// errors already start with the task's name; any other error doesn't.
func skipLine(name string, err error) string {
	if strings.HasPrefix(err.Error(), name+" ") {
		return err.Error()
	}
	return name + ": " + err.Error()
}

// firstRestored is the most recently active session resume --all brought
// back, "" when it brought none: one it skipped doesn't exist.
func firstRestored(order []string, ws map[string][]*task.Worktree) string {
	for _, sid := range order {
		if name := ws[sid][0].SessionName(); tmux.SessionExists(name) {
			return name
		}
	}
	return ""
}

// runIn types a command into a pane and runs it.
func runIn(pane, cmd string) error {
	return tmux.SendLine(pane, cmd)
}

// goneWorktrees names the worktrees whose folder is gone.
func goneWorktrees(members []*task.Worktree) string {
	var gone []string
	for _, m := range members {
		if !exists(m.Path) {
			gone = append(gone, m.Qualified())
		}
	}
	return strings.Join(gone, ", ")
}

// worktreeRows is each worktree's own record, as task.Archived takes it.
func worktreeRows(ws []*task.Worktree) []worktree.Worktree {
	rows := make([]worktree.Worktree, len(ws))
	for i, w := range ws {
		rows[i] = w.WorktreeRow()
	}
	return rows
}
