package command

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"wisp/pick"
	"wisp/setup"
	"wisp/store"
	"wisp/tmux"
	"wisp/workspace"
	"wisp/worktree"
)

// pickSession is the hidden session the always-running picker lives in.
const pickSession = "_wisp"

// RunPick is `wisp pick [--serve]`. With --serve it runs for good in the
// _wisp session, shown by prefix + s; without, it runs once in the current
// tmux pane.
func RunPick(args []string) {
	args, serve := takeFlag(args, "--serve")
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "usage: wisp pick [--serve]")
		os.Exit(1)
	}
	if os.Getenv("TMUX") == "" && os.Getenv("WISP_TMUX_SOCKET") == "" {
		fatal("wisp pick runs inside tmux (prefix + s once wisp tmux-init is in tmux.conf)")
	}
	st := openStore()
	defer st.Close()

	self := exe()
	built := modTime(self)
	db, _ := os.Stat(st.Path)
	acts := &pickActions{serve: serve, st: st, cache: map[string]setupCache{}}
	m := pick.New(pick.Options{
		Serve:      serve,
		Actions:    acts,
		Load:       func() ([]*pick.Item, error) { return pick.Load(st) },
		SetupState: acts.setupState,
		From:       func() string { return pickOpener().prev },
		// A newer wisp, or a restored database: restarting opens it afresh.
		Restart: func() bool {
			return st.NewerSchema() || !modTime(self).Equal(built) || replacedSince(st.Path, db)
		},
	})
	if _, err := tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
		fatal("%v", err)
	}
	if m.Restart() {
		st.Close()
		// The binary on disk is the newer wisp; run it in this process's place.
		if err := syscall.Exec(self, os.Args, os.Environ()); err != nil {
			fatal("restarting the picker: %v", err)
		}
	}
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

type setupCache struct {
	state pick.SetupState
	at    time.Time
}

type pickActions struct {
	serve bool
	st    *store.Store
	mu    sync.Mutex
	cache map[string]setupCache
}

// setupState is a workspace's setup as the picker shows it. It's asked on
// every redraw, so it's cached for a few seconds: working out staleness
// reads the lockfiles.
func (a *pickActions) setupState(w *workspace.Workspace) pick.SetupState {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c, ok := a.cache[w.ID]; ok && time.Since(c.at) < 3*time.Second {
		return c.state
	}
	state, _ := setupStateOf(a.st, w)
	stale, _ := setup.Stale(a.st, w)
	s := pick.SetupState{
		Running: state == setup.Running,
		Failed:  setupFailed(state),
		Stale:   stale,
	}
	a.cache[w.ID] = setupCache{s, time.Now()}
	return s
}

// opener is what prefix + s recorded: the client, the session it came
// from, and that client's last session before it. There's one, for the
// one picker: with two clients on the picker, Enter and Esc act for the
// one that opened it last, since the picker can't tell which client a
// key came from.
type opener struct{ client, prev, last string }

func pickOpener() opener {
	out, _ := tmux.Output("display-message", "-p", "#{@ws_pick_client}\t#{@ws_pick_prev}\t#{@ws_pick_last}")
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
	out, err := tmux.Output("list-sessions", "-F", "#{session_last_attached}\t#{session_name}")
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
	sw := func(t string) []string {
		if client != "" {
			return []string{"switch-client", "-c", client, "-t", t}
		}
		return []string{"switch-client", "-t", t}
	}
	var args []string
	if via != "" {
		args = append(sw(tmux.SessionTarget(via)), ";")
	}
	return tmux.Run(append(args, sw(exactTarget(target))...)...)
}

// onPicker reports whether a client is there and viewing the picker.
// display-message -c falls back to another client when that one is gone,
// so this asks list-clients.
func onPicker(client string) bool {
	out, _ := tmux.Output("list-clients", "-F", "#{client_name}\t#{client_session}")
	return slices.Contains(strings.Split(out, "\n"), client+"\t"+pickSession)
}

// targetExists reports whether a session, or a pane (%N), is still there.
func targetExists(target string) bool {
	if !strings.HasPrefix(target, "%") {
		return tmux.SessionExists(target)
	}
	// tmux answers for a closed pane with nothing, not an error.
	out, err := tmux.Output("display-message", "-p", "-t", target, "#{pane_id}")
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

func (a *pickActions) Start(it *pick.Item) error {
	if out, err := exec.Command(exe(), "resume", "--no-attach", it.Key).CombinedOutput(); err != nil {
		return fmt.Errorf("starting %s: %s", it.Key, strings.TrimSpace(string(out)))
	}
	return nil
}

func (a *pickActions) Switch(it *pick.Item, pane string) error {
	target := it.Key
	if pane != "" {
		tmux.Run("select-window", "-t", pane)
		tmux.Run("select-pane", "-t", pane)
		target = pane
	}
	if !a.serve {
		return switchFrom(opener{}, target, it.Key)
	}
	o := pickOpener()
	return switchFrom(o, target, it.Key)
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
func (a *pickActions) Remove(it *pick.Item) error {
	return runWs(removeArgs(it)...)
}

// removeArgs removes an item's whole session: a task takes --task, since
// remove otherwise wants one repo's full name. --allow-unpushed, not
// --force: remove checks again for uncommitted changes as it removes,
// since an agent may have written some since you pressed x.
func removeArgs(it *pick.Item) []string {
	if len(it.Repos) > 0 && it.Repos[0].Workspace.InTask {
		return []string{"remove", "--allow-unpushed", "--task", it.Key}
	}
	return []string{"remove", "--allow-unpushed", it.Key}
}

func (a *pickActions) Archive(it *pick.Item) error {
	return runWs("archive", it.Key)
}

// Rerun runs setup again for the item's workspaces that need it (failed
// or stale), going on past one that errors, such as one whose failed
// setup window is still open.
func (a *pickActions) Rerun(it *pick.Item) error {
	needs := func(w *workspace.Workspace) bool {
		state, _ := setupStateOf(a.st, w)
		if state == setup.Running {
			return false
		}
		stale, _ := setup.Stale(a.st, w)
		return stale || setupFailed(state)
	}
	var errs []error
	for _, name := range setupNames(it, needs) {
		if err := runWs("setup", name); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// setupNames are the full names of the item's workspaces that need setup
// again, or of all of them when none does: setup takes one workspace, and
// a task's name means several.
func setupNames(it *pick.Item, needs func(*workspace.Workspace) bool) []string {
	var all, some []string
	for _, r := range it.Repos {
		all = append(all, r.Workspace.Qualified())
		if needs(r.Workspace) {
			some = append(some, r.Workspace.Qualified())
		}
	}
	if len(some) > 0 {
		return some
	}
	return all
}

// Create runs wisp add from the repo's main checkout, then switches to it.
func (a *pickActions) Create(from *pick.Item, name string) error {
	wt := from.Repos[0].Workspace.WorktreePath
	out, err := exec.Command("git", "-C", wt, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return fmt.Errorf("finding %s's repo: %v", from.Key, err)
	}
	cmd := exec.Command(exe(), "add", "--no-attach", name)
	cmd.Dir = filepath.Dir(strings.TrimSpace(string(out)))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("creating %s: %s", name, lastLine(string(out)))
	}
	key := createdSession(a.st, from.Repos[0].Workspace.RepoName, name)
	return a.Switch(&pick.Item{Key: key, Live: true}, "")
}

// createdSession is the session of the workspace wisp add just made:
// repo/name on its own, but the task's name when a task by that name
// already existed and the workspace joined it.
func createdSession(st *store.Store, repoName, name string) string {
	qualified := repoName + "/" + name
	if w, err := workspace.Resolve(st, qualified, ""); err == nil {
		return w.SessionName()
	}
	return qualified
}

func (a *pickActions) Unsaved(it *pick.Item) (dirty, unpushed int, err error) {
	for _, r := range it.Repos {
		if !worktree.IsWorktree(r.Workspace.WorktreePath) {
			continue // gone: nothing to lose, as wisp remove sees it
		}
		d, u, err := gitUnsaved(r.Workspace.WorktreePath)
		if err != nil {
			return 0, 0, err
		}
		if u > 0 && !onBranch(r.Workspace.WorktreePath) {
			// The confirm would say the branch keeps them; none does.
			return 0, 0, pick.Refusal(fmt.Sprintf("has %d %s on a detached HEAD, which no branch keeps", u, plural(u, "commit", "commits")))
		}
		dirty, unpushed = dirty+d, unpushed+u
	}
	return dirty, unpushed, nil
}

func runWs(args ...string) error {
	out, err := exec.Command(exe(), args...).CombinedOutput()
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
	cmd, err := tmux.Output("display-message", "-p", "-t", "="+pickSession+":", "#{pane_start_command}")
	if err != nil {
		return // no _wisp session
	}
	if !strings.Contains(cmd, " pick --serve") || strings.Contains(cmd, "wspick") {
		tmux.Run("kill-session", "-t", "="+pickSession)
	}
}

// removeOldPicker stops wisp's picker session from before the rename, _ws.
func removeOldPicker() {
	cmd, err := tmux.Output("display-message", "-p", "-t", "=_ws:", "#{pane_start_command}")
	if err == nil && strings.Contains(cmd, " pick --serve") {
		tmux.Run("kill-session", "-t", "=_ws")
	}
}

// goToPane switches to an agent's pane, as wisp jump does. On the picker
// it leaves the way Enter does, passing through the session the picker was
// opened from, so prefix + L never lands on the picker.
func goToPane(pane string) error {
	out, _ := tmux.Output("display-message", "-p", "#{client_name}\t#{client_session}")
	client, session, _ := strings.Cut(out, "\t")
	if session != pickSession {
		return tmux.SwitchToPane(pane)
	}
	paneSession, err := tmux.Output("display-message", "-p", "-t", pane, "#{session_name}")
	if err != nil || paneSession == "" {
		return fmt.Errorf("%s is gone", pane)
	}
	o := pickOpener()
	o.client = client // the one on the picker now, which pressed the key
	return switchFrom(o, pane, paneSession)
}
