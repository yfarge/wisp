package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"wisp/config"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/pick"
)

// pickSession is the hidden session the always-running picker lives in.
const pickSession = "_wisp"

const pickUsage = "usage: wisp pick [--serve]"

// RunPick is `wisp pick [--serve]`. With --serve it runs for good in the
// _wisp session, shown by prefix + s; without, it runs once in the current
// tmux pane.
func RunPick(args []string) error {
	args, serve := takeFlag(args, "--serve")
	if len(args) > 0 {
		return errs.UsageText(pickUsage)
	}
	if serve {
		// prefix + s starts it, for you, even in a tmux server started
		// under Claude Code; what it runs (remove, archive) is yours.
		os.Unsetenv("CLAUDECODE")
	}
	if err := refuseAgent(caller(), "picker", "open", policycheck.Facts{}); err != nil {
		return err
	}
	if os.Getenv("TMUX") == "" && os.Getenv("WISP_TMUX_SOCKET") == "" {
		return errs.New(errs.Usage, "wisp pick runs inside tmux (prefix + s once wisp tmux-init is in tmux.conf)")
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

	m, _ := newPicker(st, cfg, serve, time.Now)
	if _, err := tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
		return err
	}
	if m.Restart() {
		st.Close()
		// The binary on disk is the newer wisp; run it in this process's place.
		if err := process.ReplaceSelf(); err != nil {
			return errs.New(errs.Internal, "restarting the picker: %w", err)
		}
	}
	return nil
}

// newPicker builds the picker RunPick runs: its loader and actions. It
// keeps one Composer for its life, whose caches keep the reload each
// second cheap (Decision 5). Its Composer has no Report: the log writes to
// stderr, which is the picker's screen, and a log file would gain a line
// each second tmux keeps failing. wisp -v list shows the same error. now
// is the clock it draws ages with.
func newPicker(st *sqlite.Store, cfg *config.Config, serve bool, now func() time.Time) (*pick.Model, *pickActions) {
	self := process.Self()
	built := modTime(self)
	db, _ := os.Stat(st.Path)
	acts := &pickActions{serve: serve}
	c := view.New(st, cfg.TasksDir)
	m := pick.New(pick.Options{
		Serve:   serve,
		Actions: acts,
		Load: func() ([]view.Item, error) {
			f, err := c.Gather(context.Background())
			if err != nil {
				return nil, err
			}
			return view.Assemble(f, now()), nil
		},
		From: func() string { return pickOpener().prev },
		// A newer wisp, or a restored database: restarting opens it afresh.
		Restart: func() bool {
			return st.NewerSchema() || !modTime(self).Equal(built) || replacedSince(st.Path, db)
		},
		Now: now,
	})
	return m, acts
}

// replacedSince reports whether the file at path is no longer the one
// stat'ed as was: wisp db restore moves the database aside and writes a
// new one, which the picker's open connections would never see. With no
// file there yet, the new one isn't written: not replaced, so far.
func replacedSince(path string, was os.FileInfo) bool {
	now, err := os.Stat(path)
	return err == nil && was != nil && !os.SameFile(was, now)
}

func modTime(path string) time.Time {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// pickActions are the picker's actions: wisp commands take the task's
// name, and tmux its session's (Decision 7).
type pickActions struct {
	serve bool
}

// opener is what prefix + s recorded: the client, the session it came
// from, and that client's last session before it. There's one, for the
// one picker: with two clients on the picker, Enter and Esc act for the
// one that opened it last, since the picker can't tell which client a
// key came from.
type opener struct{ client, prev, last string }

func pickOpener() opener {
	out, _ := tmux.DisplayMessage("", "#{@ws_pick_client}\t#{@ws_pick_prev}\t#{@ws_pick_last}")
	f := strings.Split(out, "\t")
	for len(f) < 3 {
		f = append(f, "")
	}
	return opener{f[0], f[1], f[2]}
}

// sessionsToTry are where leaving the picker can go, or pass through, in
// order: the session it was opened from, the one before that, then the
// other sessions, the most recently attached first. Some may be gone.
func sessionsToTry(o opener) []string {
	return append([]string{o.prev, o.last}, recentSessions()...)
}

// recentSessions are the running sessions, the most recently attached
// first.
func recentSessions() []string {
	out, err := tmux.ListSessions("#{session_last_attached}\t#{session_name}")
	if err != nil {
		return nil
	}
	type session struct {
		attached int64 // unix time; 0 when never attached
		name     string
	}
	var all []session
	for _, line := range strings.Split(out, "\n") {
		at, name, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		n, _ := strconv.ParseInt(at, 10, 64)
		all = append(all, session{n, name})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].attached > all[j].attached })
	names := make([]string, len(all))
	for i, s := range all {
		names[i] = s.name
	}
	return names
}

// switchFrom leaves the picker for target, a session or a pane in
// targetSession. It passes through another session first, in one tmux
// call, so the client's last session ends up as that one (prefix + L goes
// back there) and never as the picker: the session the picker was opened
// from, or when that's the target or gone, the one before it, or failing
// both, the most recently attached other session.
func switchFrom(o opener, target, targetSession string) error {
	// Checked first: the pass-through would have run before a failed
	// switch, leaving you there instead of in the picker with the error.
	if !targetExists(target) {
		return fmt.Errorf("%s is gone", target)
	}
	via := ""
	for _, s := range sessionsToTry(o) {
		if s != "" && s != targetSession && s != pickSession && tmux.SessionExists(s) {
			via = s
			break
		}
	}
	client := o.client
	if client != "" && !onPicker(client) {
		// Gone, or elsewhere: you came to the picker by tmux attach, not
		// prefix + s. Without -c, tmux moves the client viewing the picker.
		client = ""
	}
	if via != "" {
		return tmux.SwitchClient(client, tmux.SessionTarget(via), exactTarget(target))
	}
	return tmux.SwitchClient(client, exactTarget(target))
}

// onPicker reports whether a client is there and viewing the picker.
// display-message -c falls back to another client when that one is gone,
// so this asks list-clients.
func onPicker(client string) bool {
	out, _ := tmux.ListClients("", "#{client_name}\t#{client_session}")
	return slices.Contains(strings.Split(out, "\n"), client+"\t"+pickSession)
}

// targetExists reports whether a session, or a pane (%N), is still there.
func targetExists(target string) bool {
	if !strings.HasPrefix(target, "%") {
		return tmux.SessionExists(target)
	}
	// tmux answers for a closed pane with nothing, not an error.
	out, err := tmux.DisplayMessage(target, "#{pane_id}")
	return err == nil && out == target
}

// exactTarget makes a session name match only that session: tmux would
// otherwise take A for A2 when A is gone. A pane (%N) is exact already.
func exactTarget(target string) string {
	if strings.HasPrefix(target, "%") {
		return target
	}
	return tmux.SessionTarget(target)
}

func (a *pickActions) Start(it *view.Item) error {
	if out, err := process.RunSelf("resume", "--no-attach", it.Name); err != nil {
		return fmt.Errorf("starting %s: %s", it.Name, strings.TrimSpace(string(out)))
	}
	return nil
}

func (a *pickActions) Switch(it *view.Item, pane string) error {
	target := it.Session
	if pane != "" {
		// Best-effort: switchFrom below fails if the pane is gone.
		_ = tmux.SelectWindow(pane)
		_ = tmux.SelectPane(pane)
		target = pane
	}
	if !a.serve {
		return switchFrom(opener{}, target, it.Session)
	}
	o := pickOpener()
	return switchFrom(o, target, it.Session)
}

// Leave goes back to the session the picker was opened from, or when you
// removed or archived it there, to the one before; failing both, to the
// session used most recently.
func (a *pickActions) Leave() error {
	if !a.serve {
		return nil
	}
	o := pickOpener()
	for _, back := range sessionsToTry(o) {
		if back != "" && back != pickSession && tmux.SessionExists(back) {
			return switchFrom(o, back, back)
		}
	}
	return errors.New("no other session to go back to")
}

// Remove runs once the picker has checked for uncommitted changes and you
// confirmed the unpushed commits, which stay on the kept branch.
func (a *pickActions) Remove(it *view.Item) error {
	return runWs(removeArgs(it)...)
}

// removeArgs removes an item's whole task: wisp remove <task>, which for
// a record from the old layout says to run wisp migrate. --allow-unpushed,
// not --force: remove checks again for uncommitted changes as it removes,
// since an agent may have written some since you pressed x.
func removeArgs(it *view.Item) []string {
	return []string{"remove", "--allow-unpushed", it.Name}
}

func (a *pickActions) Archive(it *view.Item) error {
	return runWs("archive", it.Name)
}

// Rerun runs setup again for the item's worktrees that want it (failed,
// died or stale, and not running), going on past one that errors, such as
// one whose failed setup window is still open.
func (a *pickActions) Rerun(it *view.Item) error {
	var errs []error
	for _, name := range setupNames(it) {
		if err := runWs("setup", name); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// setupNames are the addresses (<task>/<repo>) of the item's worktrees
// whose setup wants rerunning (RepoRow.Setup.Rerun), or of all of them
// when none does.
func setupNames(it *view.Item) []string {
	var all, some []string
	for _, r := range it.Repos {
		all = append(all, r.Address)
		if r.Setup.Rerun {
			some = append(some, r.Address)
		}
	}
	if len(some) > 0 {
		return some
	}
	return all
}

// Create makes a task called name with the repo of the selected item's
// first worktree (or adds it to the task of that name), running wisp add
// from the repo's main checkout, then switches to the task.
func (a *pickActions) Create(from *view.Item, name string) error {
	wt := from.Repos[0].Path
	dir, err := repo.FindMainCheckout(wt)
	if err != nil {
		return fmt.Errorf("finding %s's repo: %v", from.Name, err)
	}
	if out, err := process.RunSelfIn(dir, "add", "--no-attach", name); err != nil {
		return fmt.Errorf("creating %s: %s", name, lastLine(string(out)))
	}
	// wisp add names the new task's session after it.
	return a.Switch(&view.Item{Name: name, Session: name, Live: true}, "")
}

func (a *pickActions) Unsaved(it *view.Item) (dirty, unpushed int, err error) {
	for _, r := range it.Repos {
		if r.Gone {
			continue // nothing to lose, as wisp remove sees it
		}
		d, u, err := gitUnsaved(r.Path)
		if err != nil {
			return 0, 0, err
		}
		if u > 0 && !onBranch(r.Path) {
			// The confirm would say the branch keeps them; none does.
			return 0, 0, pick.Refusal(fmt.Sprintf("has %d %s on a detached HEAD, which no branch keeps", u, plural(u, "commit", "commits")))
		}
		dirty, unpushed = dirty+d, unpushed+u
	}
	return dirty, unpushed, nil
}

func runWs(args ...string) error {
	out, err := process.RunSelf(args...)
	if err != nil {
		return fmt.Errorf("wisp %s: %s", strings.Join(args, " "), lastLine(string(out)))
	}
	return nil
}

func countLines(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func lastLine(s string) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimPrefix(ls[len(ls)-1], "wisp: ")
}

// pickBinding is prefix + s: it records the client, where it came from and
// its last session, resets the picker (F12) and switches the client to it.
// Pressed from the picker, it sends F11 and the picker goes back.
func pickBinding(ws string) string {
	start := fmt.Sprintf(`new-session -d -s %[1]s -x 200 -y 60 "%[2]s pick --serve" ; set-option -t %[1]s status off`, pickSession, ws)
	return fmt.Sprintf(`bind-key s {
  if-shell -F '#{==:#{session_name},%[1]s}' {
    send-keys -t %[1]s: F11
  } {
    if-shell -F '#{S:#{?#{==:#{session_name},%[1]s},1,}}' '' {
      %[2]s
    }
    set-option -gF @ws_pick_client '#{client_name}'
    set-option -gF @ws_pick_prev '#{session_name}'
    set-option -gF @ws_pick_last '#{client_last_session}'
    send-keys -t %[1]s: F12
    switch-client -t %[1]s
  }
}
`, pickSession, start)
}

// replaceForeignPicker stops a _wisp session that isn't running wisp pick (the
// prototype picker, say), so prefix + s starts the real one.
func replaceForeignPicker() {
	cmd, err := tmux.DisplayMessage(tmux.SessionTarget(pickSession), "#{pane_start_command}")
	if err != nil {
		return // no _wisp session
	}
	if !strings.Contains(cmd, " pick --serve") || strings.Contains(cmd, "wspick") {
		_ = tmux.KillSessionTarget("=" + pickSession) // a stale picker left running is replaced next time
	}
}

// removeOldPicker stops wisp's picker session from before the rename, _ws.
func removeOldPicker() {
	cmd, err := tmux.DisplayMessage(tmux.SessionTarget("_ws"), "#{pane_start_command}")
	if err == nil && strings.Contains(cmd, " pick --serve") {
		_ = tmux.KillSessionTarget("=_ws") // the old picker is harmless if it stays
	}
}

// goToPane switches to an agent's pane, as wisp jump does. On the picker
// it leaves the way Enter does, passing through the session the picker was
// opened from, so prefix + L never lands on the picker.
func goToPane(pane string) error {
	out, _ := tmux.DisplayMessage("", "#{client_name}\t#{client_session}")
	client, session, _ := strings.Cut(out, "\t")
	if session != pickSession {
		return tmux.SwitchToPane(pane)
	}
	paneSession, err := tmux.DisplayMessage(pane, "#{session_name}")
	if err != nil || paneSession == "" {
		return fmt.Errorf("%s is gone", pane)
	}
	o := pickOpener()
	o.client = client // the one on the picker now, which pressed the key
	return switchFrom(o, pane, paneSession)
}
