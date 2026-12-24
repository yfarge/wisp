package picker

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

	"wisp/apps/picker/pick"
	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/git"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// pickSession is the hidden session the always-running picker lives in.
const pickSession = "_wisp"

const pickUsage = "usage: wisp pick [--serve]"

// RunPick is `wisp pick [--serve]`. With --serve it runs for good in the
// _wisp session, shown by prefix + s; without, it runs once in the current
// tmux pane.
func RunPick(args []string) error {
	args, serve := cutFlag(args, "--serve")
	if len(args) > 0 {
		return errs.UsageText(pickUsage)
	}
	if serve {
		// prefix + s starts it, for you, even in a tmux server started
		// under an agent; what it runs (remove, archive) is yours.
		for _, name := range actor.AgentVars() {
			os.Unsetenv(name)
		}
	}
	if err := policycheck.CheckActor(localCaller(), "picker", "open", policycheck.Facts{}); err != nil {
		return err
	}
	if os.Getenv("TMUX") == "" && os.Getenv("WISP_TMUX_SOCKET") == "" {
		return errs.New(errs.Usage, "wisp pick runs inside tmux; plain wisp opens the picker from any terminal")
	}
	r, err := client.DefaultReach()
	if err != nil {
		return errs.New(errs.Internal, "%w", err)
	}
	c, err := r.Ensure(context.Background(), "picker")
	if err != nil {
		return err
	}

	// The feed runs beside the program, and stops with it.
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan pick.Feed, 1)
	fed := make(chan struct{})
	go func() {
		defer close(fed)
		pickerFeed(ctx, c, r.Paths, client.KickDetached, nil, out)
	}()
	m, _ := newPicker(serve, time.Now, out)
	_, err = tea.NewProgram(m, tea.WithAltScreen()).Run()
	cancel()
	<-fed
	if err != nil {
		return err
	}
	if m.Restart() {
		// The binary on disk is the newer wisp; run it in this process's place.
		if err := process.ReplaceSelf(); err != nil {
			return errs.New(errs.Internal, "restarting the picker: %w", err)
		}
	}
	return nil
}

// newPicker builds the picker RunPick runs: its options and actions. feed
// is pickerFeed's slot, which brings the rows. Its errors never go to
// stderr, which is the picker's screen: wispd logs tmux's. now is the
// clock it draws ages with.
func newPicker(serve bool, now func() time.Time, feed <-chan pick.Feed) (*pick.Model, *pickActions) {
	acts := &pickActions{serve: serve}
	opt := pickerOptions(serve, now, feed)
	opt.Actions = acts
	return pick.New(opt), acts
}

// pickerOptions are the picker's options but its actions: the feed's
// slot, and Restart, which says to run the wisp on disk once it is a
// newer one than this. A wispd of another build says so through the
// feed.
func pickerOptions(serve bool, now func() time.Time, feed <-chan pick.Feed) pick.Options {
	self := process.Self()
	built := modTime(self)
	return pick.Options{
		Serve:   serve,
		Feed:    feed,
		From:    func() string { return pickOpener().prev },
		Restart: func() bool { return !modTime(self).Equal(built) },
		Now:     now,
	}
}

const (
	// pickerGrace is how long the picker says nothing after wispd's watch
	// ends: a wispd back within it shows no problem (Decision 17).
	pickerGrace = 2 * time.Second
	// pickerFirstWait and pickerMaxWait bound the wait between attempts
	// to watch: none after a watch that gave a list, else 100 ms,
	// doubling to 2 s.
	pickerFirstWait = 100 * time.Millisecond
	pickerMaxWait   = 2 * time.Second
)

// pickerFeed watches wispd's tasks and hands the picker each list, and
// what's wrong while it can't (Decision 17), until ctx ends or wispd runs
// another build. out holds one Feed, the latest.
//
// A list goes out as it comes, with wispd's read error as its problem.
// When the watch ends, the feed watches again: at once after a watch that
// gave a list, else after 100 ms, doubling to 2 s. On ErrDown it kicks
// launchd quietly (client.KickQuietly). For pickerGrace after a watch ends it
// says nothing; past that, until a list comes, its problem is that wispd
// is restarting after a stopping frame (and ErrDown after one), that it
// isn't answering after ErrDown, and wispd's error otherwise. A reply
// from another build, or a 426, sends Restart, and the feed stops. clock
// is the time it waits on; nil is the real one.
func pickerFeed(ctx context.Context, c *client.Client, p client.Paths, kick func() error, clock client.Clock, out chan pick.Feed) {
	if clock == nil {
		clock = realClock{}
	}
	var (
		ended   time.Time         // when the watch ended with no list since; zero while lists come
		stopped bool              // the last end since the last list was a stopping frame
		said    string            // the problem last sent
		wait    = pickerFirstWait // before the next attempt
	)
	for {
		listed, other := false, false
		wctx, cancel := context.WithCancel(ctx)
		err := c.WatchTasks(wctx, func(l client.TaskList) {
			if l.Build != "" && l.Build != c.Build() {
				other = true
				cancel()
				return
			}
			listed = true
			said = ""
			if l.Error != "" {
				said = "wispd: " + l.Error
			}
			offer(out, pick.Feed{List: &pick.List{Items: l.Tasks, Config: l.Config}, Problem: said})
		})
		cancel()
		var skew *client.SkewError
		if other || errors.As(err, &skew) {
			offer(out, pick.Feed{Restart: true})
			return
		}
		if ctx.Err() != nil {
			return
		}
		if listed {
			ended, stopped, wait = time.Time{}, false, 0
		}
		now := clock.Now()
		if ended.IsZero() {
			ended = now
		}
		var stopping *client.StoppingError
		down := errors.Is(err, client.ErrDown)
		switch {
		case errors.As(err, &stopping):
			stopped = true
		case down:
			client.KickQuietly(p, kick, now)
		default:
			stopped = false
		}
		text := watchProblem(err)
		switch {
		case stopped:
			text = "wispd is restarting; trying again"
		case down:
			text = "wispd isn't answering; trying again"
		}
		if now.Sub(ended) >= pickerGrace && text != said {
			said = text
			offer(out, pick.Feed{Problem: text})
		}
		if wait > 0 && clock.Sleep(ctx, wait) != nil {
			return
		}
		wait = min(max(2*wait, pickerFirstWait), pickerMaxWait)
	}
}

// watchProblem is how the picker says why wispd's watch ended: "wispd: "
// and the error, without a "wispd: " or "wispd is unavailable: " of its
// own (client.FromWire adds the first to a code wisp doesn't know).
func watchProblem(err error) string {
	text := client.FromWire(err).Error()
	text = strings.TrimPrefix(text, client.ErrUnavailable.Error()+": ")
	text = strings.TrimPrefix(text, "wispd: ")
	return "wispd: " + text
}

// offer puts f in out, the feed's slot of one, merged with a Feed still
// waiting there, so the model gets the latest without losing a list: the
// newer list, else the older; the newer problem, unless f says only
// Restart; and Restart from either. Only the feed sends, so the send
// never blocks.
func offer(out chan pick.Feed, f pick.Feed) {
	select {
	case old := <-out:
		if f.Restart && f.List == nil && f.Problem == "" {
			f.Problem = old.Problem
		}
		if f.List == nil {
			f.List = old.List
		}
		f.Restart = f.Restart || old.Restart
	default:
	}
	out <- f
}

// realClock is the time pickerFeed waits on outside tests.
type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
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

func (a *pickActions) Start(it *wire.Task) error {
	if out, err := process.RunSelf("resume", "--no-attach", it.Name); err != nil {
		return fmt.Errorf("starting %s: %s", it.Name, strings.TrimSpace(string(out)))
	}
	return nil
}

func (a *pickActions) Switch(it *wire.Task, pane string) error {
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
// session used most recently. Opened by wisp from outside tmux, it
// detaches, back to that shell.
func (a *pickActions) Leave() error {
	if !a.serve {
		return nil
	}
	o := pickOpener()
	if o.client == fromShell {
		return tmux.DetachClient()
	}
	for _, back := range sessionsToTry(o) {
		if back != "" && back != pickSession && tmux.SessionExists(back) {
			return switchFrom(o, back, back)
		}
	}
	return errors.New("no other session to go back to")
}

// Remove runs once the picker has checked for uncommitted changes and you
// confirmed the unpushed commits, which stay on the kept branch.
func (a *pickActions) Remove(it *wire.Task) error {
	return runWs(removeArgs(it)...)
}

// removeArgs removes an item's whole task: wisp remove <task>, which for
// a record from the old layout says to run wisp migrate. --allow-unpushed,
// not --force: remove checks again for uncommitted changes as it removes,
// since an agent may have written some since you pressed x.
func removeArgs(it *wire.Task) []string {
	return []string{"remove", "--allow-unpushed", it.Name}
}

func (a *pickActions) Archive(it *wire.Task) error {
	return runWs("archive", it.Name)
}

// Rerun runs setup again for the item's worktrees that want it (failed,
// died or stale, and not running), going on past one that errors, such as
// one whose failed setup window is still open.
func (a *pickActions) Rerun(it *wire.Task) error {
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
func setupNames(it *wire.Task) []string {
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
func (a *pickActions) Create(from *wire.Task, name string) error {
	wt := from.Repos[0].Path
	dir, err := git.MainCheckout(context.Background(), wt)
	if err != nil {
		return fmt.Errorf("finding %s's repo: %v", from.Name, err)
	}
	if out, err := process.RunSelfIn(dir, "add", "--no-attach", name); err != nil {
		return fmt.Errorf("creating %s: %s", name, lastOutputLine(string(out)))
	}
	// wisp add names the new task's session after it.
	return a.Switch(&wire.Task{Name: name, Session: name, Live: true}, "")
}

func (a *pickActions) Unsaved(it *wire.Task) (dirty, unpushed int, err error) {
	for _, r := range it.Repos {
		if r.Gone {
			continue // nothing to lose, as wisp remove sees it
		}
		// err says git couldn't tell, which is no reason to think nothing
		// would be lost.
		u, err := git.UnsavedIn(context.Background(), r.Path)
		if err != nil {
			return 0, 0, err
		}
		if u.Unpushed > 0 && !git.OnBranch(context.Background(), r.Path) {
			// The confirm would say the branch keeps them; none does.
			commits := "commits"
			if u.Unpushed == 1 {
				commits = "commit"
			}
			return 0, 0, pick.Refusal(fmt.Sprintf("has %d %s on a detached HEAD, which no branch keeps", u.Unpushed, commits))
		}
		dirty, unpushed = dirty+u.Dirty, unpushed+u.Unpushed
	}
	return dirty, unpushed, nil
}

func runWs(args ...string) error {
	out, err := process.RunSelf(args...)
	if err != nil {
		return fmt.Errorf("wisp %s: %s", strings.Join(args, " "), lastOutputLine(string(out)))
	}
	return nil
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
