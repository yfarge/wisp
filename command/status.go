package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wisp/config"
	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-agent/conversation"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-platform-notification/channel"
	"wisp/lib/domain-platform-notification/desktop"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-status/notify"
	"wisp/lib/domain-status/status"
	taskmembers "wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/claude"
	gwnotify "wisp/lib/gateway/notify"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// settle is how old a status must be before the 5-second check corrects
// it, so a hook and the check racing can't flip it.
const settle = 3 * time.Second

// quietStore opens wisp.db for the commands tmux and Claude run many times a
// minute: no wait for wispd, no migration, no import, no backup, and no
// output when it fails. A database behind this build kicks wispd.
func quietStore() (*sqlite.Store, error) {
	p, err := client.DefaultPaths()
	if err != nil {
		return nil, err
	}
	return openQuietly(p, detachedKick, time.Now())
}

const paneUsage = "usage: wisp pane status <working|needs_you|done|idle|none> [--reason r] [--agent name] [--pane %N]\n       wisp pane register [%N]\n       wisp pane seen [%N]\n       wisp pane set-resume [--pid <owner>] [--cwd <dir>] -- <command…>\n       wisp pane set-resume --clear"

// RunPane handles `wisp pane <register|status|seen>`, the agent-agnostic
// status commands. Each finds its pane through --pane or $TMUX_PANE.
//
//	wisp pane register [%N]
//	wisp pane status <working|needs_you|done|idle|none> [--reason r] [--agent name] [--pane %N]
//	wisp pane seen [%N]
//
// Agents may run it: Claude Code's hooks run it as the agent. Stage 7's
// caller check scopes it.
func RunPane(args []string) error {
	usage := errs.UsageText(paneUsage)
	if len(args) < 1 {
		return usage
	}
	target := os.Getenv("TMUX_PANE")
	switch args[0] {
	case "set-resume":
		return setResume(target, args[1:])
	case "register", "seen":
		if len(args) > 2 {
			return usage
		}
		if len(args) == 2 {
			target = args[1]
		}
		if target == "" {
			return nil
		}
		st, err := quietStore()
		if err != nil {
			return nil
		}
		defer st.Close()
		if args[0] == "register" {
			_, err := registerPane(st, target)
			logErr("registering pane "+target, err)
		} else {
			markSeen(st, target)
		}
	case "status":
		if len(args) < 2 {
			return usage
		}
		s := status.Status(args[1])
		if s == "none" {
			s = status.None
		}
		switch s {
		case status.None, status.Working, status.NeedsYou, status.Done, status.Idle:
		default:
			return usage
		}
		reason, agent := "", ""
		for i := 2; i < len(args); i++ {
			if i+1 >= len(args) {
				return usage
			}
			switch args[i] {
			case "--reason":
				reason = args[i+1]
			case "--agent":
				agent = args[i+1]
			case "--pane":
				target = args[i+1]
			default:
				return usage
			}
			i++
		}
		if target == "" {
			return errs.New(errs.NotFound, "not in a tmux pane (no $TMUX_PANE); pass --pane")
		}
		st, err := quietStore()
		if err != nil {
			return err
		}
		defer st.Close()
		if _, err := report(st, target, status.Change{Status: s, Reason: reason, Agent: agent, Source: status.SourceHook}, true); err != nil {
			return err
		}
	default:
		return usage
	}
	return nil
}

// registerPane tags a pane in a wisp session with @ws_pane and records it.
// It returns the pane, with WsPane "" when it isn't in a wisp session.
func registerPane(st *sqlite.Store, target string) (tmux.Pane, error) {
	p, err := paneInfo(st, target)
	if err != nil || p.WsSession == "" {
		return p, err
	}
	if p.WsPane == "" {
		// tmux hooks and wisp itself may register a new pane at once: the
		// first id set is the pane's.
		id, err := claimPaneTag(p.ID, string(qid.NewOf[qid.Pane](time.Now())))
		if err != nil {
			return p, err
		}
		p.WsPane = id
	}
	return p, pane.Register(st, pane.Pane{ID: pane.ID(p.WsPane), SessionID: qid.Qid(p.WsSession), TmuxPane: p.ID, Window: p.Window})
}

// tagPanes registers every pane of a session wisp just built.
func tagPanes(st *sqlite.Store, session string) {
	panes, err := livePanes(st)
	if err != nil {
		return
	}
	for _, p := range panes {
		if p.Session == session {
			_, err := registerPane(st, p.ID)
			logErr("registering pane "+p.ID, err)
		}
	}
}

// report applies a status change to the pane target, updates the window's
// icon, and, when asked, schedules a notification for notify.Delay later
// and starts a waker to deliver it. A status is held by the pane's agent,
// so a change in a pane with no open agent starts one, named by the
// harness the change names, if any: wisp missed its SessionStart, or the
// harness reports by hand. A setup window's status is its setup run's.
// Panes outside wisp sessions are left alone.
func report(st *sqlite.Store, target string, c status.Change, notifyChange bool) (bool, error) {
	return reportFrom(st, target, c, notifyChange, agent.SourceHook, "")
}

// reportFrom is report, with the source and the harness's conversation
// that agent.Start gets when the change needs the pane's agent.
func reportFrom(st *sqlite.Store, target string, c status.Change, notifyChange bool, source, conversationID string) (bool, error) {
	p, err := registerPane(st, target)
	if err != nil || p.WsPane == "" {
		return false, err
	}
	if c.SetupRunID == 0 {
		if c.Status != status.None {
			if _, err := agent.Start(st, pane.ID(p.WsPane), qid.Qid(p.WsSession), c.Agent, source, conversationID); err != nil {
				return false, err
			}
		} else if _, open, err := agent.Current(st, pane.ID(p.WsPane)); err != nil || !open {
			return false, err // a pane with no agent has no status to clear
		}
	}
	c.PaneID, c.SessionID, c.TmuxPane, c.Window = pane.ID(p.WsPane), qid.Qid(p.WsSession), p.ID, p.Window
	if c.Status == status.Done && p.Looking {
		c.Status = status.Idle // you watched it finish
	}
	changed, err := status.Set(st, c)
	if err != nil || !changed {
		return changed, err
	}
	logErr("touching task "+p.WsSession, touchTask(st, task.ID(p.WsSession), time.Now()))
	refreshIcon(st, p.Window)
	if notifyChange && notify.Owed(c.Status) {
		if err := notify.Schedule(st, pane.ID(p.WsPane)); err != nil {
			logErr("scheduling a notification for "+p.WsPane, err)
		} else {
			spawnNotify()
		}
	}
	return true, nil
}

// touchTask records activity in a task's worktrees, in one transaction; an
// older time than the one recorded changes nothing. A session id that names
// no task touches nothing.
func touchTask(st *sqlite.Store, taskID task.ID, at time.Time) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ids, err := taskmembers.WorktreesOf(tx, taskID)
	if err != nil {
		return err
	}
	if err := worktree.Touch(tx, ids, at); err != nil {
		return err
	}
	return tx.Commit()
}

func refreshIcon(st *sqlite.Store, window string) {
	if window == "" {
		return
	}
	if icon, err := status.WindowIcon(st, window); err == nil {
		_ = tmux.SetWindowOption(window, "@ws_icon", icon) // cosmetic: the next check redraws it
	}
}

// markSeen drops the pane's pending notification and marks a done pane
// idle once you look at it. The hooks that call it also fire when the
// picker passes through a session on its way elsewhere; by the time this
// runs, you aren't looking at that one.
func markSeen(st *sqlite.Store, target string) {
	p, err := paneInfo(st, target)
	if err != nil || p.WsPane == "" || !p.Looking {
		return
	}
	logErr("touching task "+p.WsSession, touchTask(st, task.ID(p.WsSession), time.Now())) // a focus is activity
	logErr("dropping the notification for "+p.WsPane, notify.Drop(st, pane.ID(p.WsPane)))
	if changed, _ := status.Seen(st, pane.ID(p.WsPane)); changed {
		refreshIcon(st, p.Window)
	}
}

const hookUsage = "usage: wisp hook claude <event>"

// RunHook handles `wisp hook claude <event>`, which Claude Code's hooks
// call with the event's JSON on stdin. It fails only on its usage: a status
// problem must not get in the agent's way.
//
// Agents may run it: Claude Code's hooks run it as the agent. Stage 7's
// caller check scopes it.
func RunHook(args []string) error {
	if len(args) != 2 || args[0] != "claude" {
		return errs.UsageText(hookUsage)
	}
	event := args[1]
	in, _ := claude.ParseInput(os.Stdin)
	target := os.Getenv("TMUX_PANE")
	if target == "" {
		return nil
	}
	act := status.Map(event, in)
	resume := event == "SessionStart" || event == "CwdChanged"
	if act.Kind == status.KindIgnore && !resume {
		return nil
	}
	// A `claude -p` run in the pane, started by its agent or a script, has
	// the pane's $TMUX_PANE, so its hooks come here too. It isn't the pane's
	// agent: its status and conversation aren't the pane's.
	if claudeh.UnderPrintRun(os.Getppid(), processes()) {
		return nil
	}
	st, err := quietStore()
	if err != nil {
		return nil
	}
	defer st.Close()

	// Resume records come first: a compaction's SessionStart changes no
	// status but may change the conversation.
	switch event {
	case "SessionStart":
		if paneID, ok := startClaude(st, target, in); ok {
			holds := func(tok string) bool { return tokenHolds(st, paneID, tok) }
			tokenForClaude(os.Getenv, holds, ownToken(os.Getenv))
		}
		recordClaude(st, target, in)
	case "CwdChanged":
		if p, err := paneInfo(st, target); err == nil && p.WsPane != "" {
			cwd := in.NewCwd
			if cwd == "" {
				cwd = in.Cwd
			}
			logErr("recording the working folder", agent.SetResumeCwd(st, pane.ID(p.WsPane), cwd))
		}
	}
	if act.Kind == status.KindIgnore {
		return nil
	}

	c := status.Change{Status: act.Status, Reason: act.Reason, Agent: "claude", Source: status.SourceHook}
	if act.Kind == status.KindClear {
		c.Status, c.Reason = status.None, ""
	}
	if _, err := report(st, target, c, true); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: %v\n", err)
		return nil
	}

	// Claude quit: its agent ends. /clear and /resume end a session too,
	// but the same agent goes on in another conversation.
	if event == "SessionEnd" && in.Reason != "clear" && in.Reason != "resume" && in.AgentType == "" {
		if p, err := paneInfo(st, target); err == nil && p.WsPane != "" {
			logErr("ending the agent of "+p.WsPane, agent.End(st, pane.ID(p.WsPane), time.Now()))
		}
	}

	if event == "UserPromptSubmit" {
		if p, err := paneInfo(st, target); err == nil && p.WsPane != "" {
			applyTitle(st, task.ID(p.WsSession), pane.ID(p.WsPane), os.Stdout)
		}
	}

	if event == "SessionStart" || act.Kind == status.KindStop {
		p, err := paneInfo(st, target)
		if err != nil || p.WsPane == "" {
			return nil
		}
		info := agent.Info{SessionID: in.SessionID, TranscriptPath: in.TranscriptPath}
		// At SessionStart too: a resumed conversation has its title already.
		if in.TranscriptPath != "" {
			t := claude.ReadTranscript(in.TranscriptPath)
			info.Title, info.Recap, info.RecapAt = t.Title, t.Recap, t.RecapAt
			info.LastPrompt, info.LastReply = t.LastPrompt, t.LastReply
		}
		switch {
		case event == "SessionStart":
			logErr("recording the conversation", conversation.New(st, pane.ID(p.WsPane), info))
		case in.TranscriptPath != "":
			logErr("saving the transcript", conversation.SaveTranscript(st, pane.ID(p.WsPane), info))
		default:
			logErr("recording the conversation", conversation.New(st, pane.ID(p.WsPane), info))
		}
	}
	return nil
}

// startClaude records, on SessionStart, that Claude started in the pane:
// Claude's source says whether it's the pane's agent going on (/clear,
// compaction, a resume) or a new one. A subagent's SessionStart isn't the
// pane's agent's. A Claude wisp agent started holds the token of the
// agent wispd started for it: while that is the pane's open agent, it
// goes on, whatever Claude's source, and startClaude keeps it. It gives
// the pane whose agent it recorded or kept, and whether it did.
func startClaude(st *sqlite.Store, target string, in claude.Input) (pane.ID, bool) {
	if in.AgentType != "" {
		return "", false
	}
	p, err := registerPane(st, target)
	if err != nil || p.WsPane == "" {
		return "", false
	}
	if heldByToken(st, pane.ID(p.WsPane)) {
		return pane.ID(p.WsPane), true
	}
	_, err = agent.Start(st, pane.ID(p.WsPane), qid.Qid(p.WsSession), "claude", in.Source, in.SessionID)
	logErr("starting the agent of "+p.WsPane, err)
	return pane.ID(p.WsPane), err == nil
}

// tokenForClaude leaves Claude's env file ($CLAUDE_ENV_FILE), which
// Claude Code sources for its Bash tool only, exporting only tokens that
// hold for the pane's open agent, whose SessionStart has just recorded or
// kept it (writeClaudeToken). A Claude you started yourself gets that
// agent's token there, so the token never reaches the pane's shell; own
// asks wispd for it. A Claude that holds a token already (WISP_AGENT:
// wisp agent started it) asks for none, as /own refuses a caller that
// sends one, but its file still loses every dead line: Claude's Bash
// would source a dead token over the one it holds. With no answer,
// Claude has no token, and the parent check still finds it. Why goes to
// hook.log, except a 409: the pane's agent holds a token already, which
// a /clear that gets a new env file meets, and that token stays the
// agent's. The token never goes to hook.log.
func tokenForClaude(getenv func(string) string, holds func(tok string) bool, own func() (string, error)) {
	file := getenv("CLAUDE_ENV_FILE")
	if file == "" {
		return
	}
	if getenv(actor.EnvToken) != "" {
		own = nil
	}
	err := writeClaudeToken(file, holds, own)
	if we := (*wire.Error)(nil); !errors.As(err, &we) || we.Code != string(errs.Conflict) {
		logErr("giving Claude its wisp token", err)
	}
}

// ownToken asks wispd, once, within client.ProbeBudget, for a token of
// the open agent of this hook's pane (POST /v1/agents/own, which finds the
// pane from the hook's processes). It sends no token: getenv's WISP_AGENT
// is unset when tokenForClaude asks.
func ownToken(getenv func(string) string) func() (string, error) {
	return func() (string, error) {
		p, err := client.DefaultPaths()
		if err != nil {
			return "", err
		}
		got, err := client.New(p.Socket, client.WithKind("hook"), client.WithEnv(getenv)).OwnAgent(context.Background(), client.ProbeBudget)
		return got.Token, err
	}
}

// tokenHolds reports whether tok is a token of the pane's open agent: it
// names that agent, which is open, and matches its stored hash. It reads
// the store only, as caller.Decide does for a token.
func tokenHolds(st *sqlite.Store, paneID pane.ID, tok string) bool {
	id, _, ok := agentcaller.Parse(tok)
	if !ok {
		return false
	}
	row, found, err := agent.ByID(st.DB, agent.ID(id))
	logErr("reading the agent of Claude's token", err)
	open, isOpen, err := agent.Current(st, paneID)
	logErr("reading the agent of "+string(paneID), err)
	return found && isOpen && row.Open && row.ID == open && row.HasToken && agentcaller.ClaimOf(tok).Matches(row.TokenHash)
}

// claudeTokenLine is the start of the line Claude's env file exports a
// token with.
const claudeTokenLine = "export " + actor.EnvToken + "="

// writeClaudeToken leaves Claude's env file exporting only tokens that
// hold (the pane's open agent's), and one when own gives one. It removes
// every WISP_AGENT line whose token doesn't hold, so a dead token never
// outlives its agent: a token that matches nothing makes Claude an agent
// with no task, where no token leaves the parent check to decide. When a
// line that holds is left, or own is nil, it asks nothing. Otherwise it
// appends export WISP_AGENT=<token> with the token own gives; when own
// fails, or gives an answer that isn't a token, the file keeps none. The
// file is 0600 before the token goes in, whoever made it. A symlinked
// file is left alone. Its errors never hold the token.
func writeClaudeToken(file string, holds func(tok string) bool, own func() (string, error)) error {
	have, err := readEnvFile(file)
	if err != nil {
		return err
	}
	dead, held, anyDead := map[string]bool{}, false, false
	for _, line := range strings.SplitAfter(have, "\n") {
		if tok, ok := tokenOfLine(line); ok {
			if _, seen := dead[tok]; !seen {
				dead[tok] = !holds(tok)
			}
			held, anyDead = held || !dead[tok], anyDead || dead[tok]
		}
	}
	if anyDead {
		if err := replaceFile(file, func(text string) string { return withoutTokens(text, dead) }); err != nil {
			return err
		}
	}
	if held || own == nil {
		return nil
	}
	tok, err := own()
	if err != nil {
		return err
	}
	if _, _, ok := agentcaller.Parse(tok); !ok {
		return errs.New(errs.Internal, "wispd's answer isn't an agent's token")
	}
	return appendLine(file, claudeTokenLine+tok+"\n")
}

// tokenOfLine is the token a line of Claude's env file exports as
// WISP_AGENT, and whether it exports one.
func tokenOfLine(line string) (string, bool) {
	return strings.CutPrefix(strings.TrimSpace(line), claudeTokenLine)
}

// withoutTokens is text without the WISP_AGENT lines whose token dead
// marks. A token it doesn't know was appended since it was read, by
// another SessionStart, which writes only a token wispd just gave: it
// stays.
func withoutTokens(text string, dead map[string]bool) string {
	var kept strings.Builder
	for _, line := range strings.SplitAfter(text, "\n") {
		if tok, ok := tokenOfLine(line); ok && dead[tok] {
			continue
		}
		kept.WriteString(line)
	}
	return kept.String()
}

// readEnvFile is Claude's env file's text, "" when there is none yet. It
// doesn't follow a symlink (envFileErr).
func readEnvFile(file string) (string, error) {
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", envFileErr(err)
	}
	b, err := io.ReadAll(f)
	return string(b), errors.Join(err, f.Close())
}

// envFileErr says why Claude's env file couldn't be opened: for a symlink,
// that wisp leaves it alone. Whoever can plant the link can read the
// token anyway, but wisp doesn't chmod or write a file it didn't mean to.
func envFileErr(err error) error {
	if errors.Is(err, syscall.ELOOP) {
		return fmt.Errorf("leaving Claude's env file alone, as it is a symlink: %w", err)
	}
	return err
}

// replaceFile makes file hold edit of its text, at once: a 0600 file in
// the same folder, renamed over it. It reads the file only once the new
// one is ready to take the text, and renames it straight after, so a line
// another hook appends between the read and the rename, which is lost,
// has as short a window as it can without a lock.
func replaceFile(file string, edit func(text string) string) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*")
	if err != nil {
		return err
	}
	err = tmp.Chmod(0o600)
	if err == nil {
		var text string
		if text, err = readEnvFile(file); err == nil {
			_, err = tmp.WriteString(edit(text))
		}
	}
	if err = errors.Join(err, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	if err != nil {
		_ = os.Remove(tmp.Name()) // best effort: the error says what failed
	}
	return err
}

// appendLine appends line to file, which it makes 0600 first, in one
// write. When the file doesn't end in a newline as it is written, one
// goes first, so the line never joins the one before it. It doesn't
// follow a symlink.
func appendLine(file, line string) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return envFileErr(err)
	}
	err = f.Chmod(0o600)
	if err == nil {
		var fi os.FileInfo
		if fi, err = f.Stat(); err == nil && fi.Size() > 0 {
			end := make([]byte, 1)
			if _, err = f.ReadAt(end, fi.Size()-1); err == nil && end[0] != '\n' {
				line = "\n" + line
			}
		}
	}
	if err == nil {
		_, err = f.WriteString(line)
	}
	return errors.Join(err, f.Close())
}

// heldByToken reports whether this hook's own token (WISP_AGENT), as
// caller.Decide reads it, names the pane's open agent. With no token it
// decides nothing, so a hook pays for no ps.
func heldByToken(st *sqlite.Store, paneID pane.ID) bool {
	if os.Getenv(actor.EnvToken) == "" {
		return false
	}
	a := currentActor(st)
	open, ok, err := agent.Current(st, paneID)
	logErr("reading the agent of "+string(paneID), err)
	return ok && a.AgentID != "" && a.AgentID == string(open)
}

// spawnNotify starts a detached `wisp _notify`, the waker: it delivers
// the notifications due by then.
func spawnNotify() {
	_ = process.SpawnDetached([]string{process.Self(), "_notify"}) // best effort
}

// RunNotify is `wisp _notify`, the waker. It waits notify.Delay, then
// delivers every pending notification due by then, to the desktop. It
// ignores its arguments: an older build's waker names a pane and a status
// time.
//
// Agents may run it: a status change starts it, and Claude Code's hooks
// report the agent's status as the agent. Stage 7's caller check scopes it.
func RunNotify(args []string) error {
	time.Sleep(notify.Delay)
	st, err := quietStore()
	if err != nil {
		return nil // a background command: it has no one to tell
	}
	defer st.Close()
	look := func(tmuxPane string) (string, bool, error) {
		p, err := paneInfo(st, tmuxPane)
		return p.Session, p.Looking, err
	}
	logErr("notifying", notify.Deliver(st, time.Now(), look, channel.New(desktop.New(gwnotify.FromEnv()))))
	return nil
}

// RunStatusLine is `wisp status-line`, which tmux runs on every status-bar
// redraw (every 5 s). It checks the statuses against Claude's own view,
// then prints the sessions waiting on you. Agents may run it: it only
// brings statuses in line with Claude's own view. Stage 7's caller check
// scopes it.
func RunStatusLine(args []string) error {
	st, err := quietStore()
	if err != nil {
		return nil // tmux draws this on every redraw: no errors in the bar
	}
	defer st.Close()
	check(st, time.Now())
	keepRestore(st)
	q, err := status.Queue(st)
	if err != nil {
		return nil
	}
	fmt.Print(queueLine(q))
	return nil
}

// queueLine renders the queue for the status bar, at most five sessions.
func queueLine(q []status.Entry) string {
	if len(q) == 0 {
		return ""
	}
	var parts []string
	for i, e := range q {
		if i == 5 {
			parts = append(parts, fmt.Sprintf("#[dim]+%d#[default]", len(q)-5))
			break
		}
		icon := status.Icon(e.Status, e.Reason)
		if e.Count > 1 {
			icon += fmt.Sprintf("#[fg=colour245]%d#[default]", e.Count)
		}
		parts = append(parts, icon+" "+e.Session)
	}
	return strings.Join(parts, "  ") + "  "
}

// check corrects pane statuses: panes that are gone lose their status, and
// each Claude's status is checked against `claude agents --json`.
func check(st *sqlite.Store, now time.Time) {
	// A pane whose tags can't be read would look gone, and its agent end.
	panes, err := livePanes(st)
	if err != nil {
		return
	}
	live := map[string]tmux.Pane{}
	for _, p := range panes {
		live[p.ID] = p
	}

	agents, agentsOK := claudeAgents()
	byPane := map[string]claude.Agent{}
	if agentsOK && len(agents) > 0 {
		parents := snapshot.Parents(processes())
		panePids := map[int]string{}
		for _, p := range panes {
			if p.WsSession != "" {
				panePids[p.PID] = p.ID
			}
		}
		for _, a := range agents {
			if id := pane.Of(a.PID, parents, panePids); id != "" {
				byPane[id] = a
			}
		}
	}

	// A correction into needs you notifies, as a hook's report does: some
	// waits only the check sees (a sandbox request). Not for the first
	// status wisp sees of an agent, which may be long-standing, and not into
	// done: the check's done is an Esc you pressed; a turn that ends on its
	// own reports done through the Stop hook.
	// from is the status the correction was decided from: a hook that
	// wrote since wins. A pane with no open agent gets one as a resume of
	// the Claude's conversation, as learnAgent would: Claude may have quit
	// since `claude agents` listed it, and its agent ended.
	set := func(p tmux.Pane, a claude.Agent, from status.Expect, s status.Status, reason string) {
		if s == status.Done && p.Active && tmux.FocusedSessions()[p.Session] {
			s = status.Idle
		}
		notifies := from.Status != status.None && s == status.NeedsYou
		_, err := reportFrom(st, p.ID, status.Change{Status: s, Reason: reason, Agent: "claude", Source: status.SourceCheck, Expect: &from},
			notifies, agent.SourceCheck, a.SessionID)
		logErr("correcting pane "+p.ID, err)
	}

	// Panes that are gone lose their %N, which tmux hands out again after
	// a restart, with or without a status: `wisp explain %N` must find the
	// pane there now. Their harness went with them, so their agent ends:
	// restore reopens it, and so does resuming its conversation elsewhere.
	// Only an agent started by now ends, not one started in the pane since
	// tmux was listed.
	detach := func(row *status.Pane) {
		logErr("detaching pane "+string(row.ID), status.Detach(st, row.ID, status.SourceCheck))
		logErr("ending the agent of "+string(row.ID), agent.End(st, row.ID, now))
		refreshIcon(st, row.Window)
	}
	placed, _ := status.Placed(st)
	for _, row := range placed {
		if lp, ok := live[row.TmuxPane]; !ok || lp.WsPane != string(row.ID) {
			detach(row)
		}
	}

	known, _ := status.Live(st)
	seen := map[string]bool{}
	for _, row := range known {
		lp, ok := live[row.TmuxPane]
		if !ok || lp.WsPane != string(row.ID) {
			detach(row)
			continue
		}
		seen[lp.ID] = true
		if lp.Window != row.Window {
			// Moved to another window (break-pane, join-pane), which fires no
			// hook wisp listens to: its icon goes along.
			logErr("moving pane "+string(row.ID), pane.Register(st, pane.Pane{ID: row.ID, SessionID: row.SessionID, TmuxPane: lp.ID, Window: lp.Window}))
			refreshIcon(st, row.Window)
			refreshIcon(st, lp.Window)
		}
		if row.Agent != "claude" || !agentsOK || now.Sub(row.StatusSince) < settle {
			continue
		}
		read := status.Expect{Status: row.Status, Since: row.StatusSince}
		a, ok := byPane[lp.ID]
		if !ok { // Claude exited without SessionEnd
			// Its pane is still here, so this isn't tmux dying (those panes
			// are detached above): Claude quit, and its agent ends: the one
			// that had the status read, not one started since. A hook that
			// wrote since wins.
			changed, err := report(st, lp.ID, status.Change{Status: status.None, Source: status.SourceCheck, Expect: &read}, false)
			logErr("clearing pane "+lp.ID, err)
			if changed {
				logErr("ending the agent of "+string(row.ID), agent.End(st, row.ID, read.Since))
			}
			continue
		}
		if s, reason, change := status.Correct(row.Status, row.Reason, a); change {
			set(lp, a, read, s, reason)
		}
	}
	// Claudes wisp has no status for, like ones started before the hooks.
	for id, a := range byPane {
		if !seen[id] {
			if s, reason, change := status.Correct(status.None, "", a); change {
				set(live[id], a, status.Expect{Status: status.None}, s, reason)
			}
		}
	}
	// Agents wisp hasn't heard from: their conversation and resume command.
	if len(byPane) > 0 {
		var procs map[int]snapshot.Proc
		procOf := func(pid int) ([]string, string) {
			if procs == nil {
				procs = map[int]snapshot.Proc{}
				for _, p := range processes() {
					procs[p.PID] = p
				}
			}
			p, ok := procs[pid]
			if !ok {
				return nil, ""
			}
			return strings.Fields(p.Args), startTimes([]int{pid})[pid]
		}
		projects := claudeProjectsDir()
		for id, a := range byPane {
			if lp := live[id]; lp.WsPane != "" {
				learnAgent(st, pane.ID(lp.WsPane), qid.Qid(lp.WsSession), a, projects, procOf)
			}
		}
	}
	logErr("pruning events", status.PruneEvents(st, now))
}

// claudeProjectsDir is where Claude Code keeps conversations.
func claudeProjectsDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "projects")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "projects")
}

func claudeAgents() ([]claude.Agent, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := claude.ListAgents(ctx)
	if err != nil {
		return nil, false
	}
	agents, err := claude.ParseAgents(out)
	return agents, err == nil
}

// RunJump is `wisp jump` (prefix + N): switch to the pane waiting longest.
// It's the user's: prefix + N runs it without an agent's variables
// (withoutAgentVars), so a tmux server started under an agent doesn't make
// it an agent's.
func RunJump(args []string) error {
	if err := refuseAgent(caller(), "pane", "jump", policycheck.Facts{}); err != nil {
		return err
	}
	st, err := quietStore()
	if err != nil {
		return err
	}
	defer st.Close()
	q, err := status.Queue(st)
	if err != nil {
		return err
	}
	if len(q) == 0 {
		_ = tmux.ShowMessage("wisp: nothing is waiting on you") // cosmetic
		return nil
	}
	return goToPane(q[0].TmuxPane)
}

const explainUsage = "usage: wisp explain <task | %N | pane id>"

// RunExplain is `wisp explain <task | %N | pane id>`: a pane's recent status
// events and where they came from, for a status that looks wrong.
func RunExplain(args []string) error {
	if len(args) != 1 {
		return errs.UsageText(explainUsage)
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()

	var panes []*status.Pane
	arg := args[0]
	switch {
	case strings.HasPrefix(arg, "%"):
		if p, _ := status.ByTmuxPane(st, arg); p != nil {
			panes = append(panes, p)
		}
	default:
		// People see a pane's display id: it names the pane as its qid does.
		id, _ := qid.ParseOf[qid.Pane](arg)
		if byDisplay, _ := pane.ByDisplayID(st.DB, arg); byDisplay != "" {
			id = byDisplay
		}
		if p, _ := status.Get(st, id); p != nil {
			panes = append(panes, p)
		} else {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			t, err := lookupTarget(st, cfg, arg)
			if err != nil {
				return err
			}
			panes, _ = status.SessionPanes(st, t.Task.ID.Qid())
		}
	}
	if len(panes) == 0 {
		return errs.New(errs.NotFound, "no panes recorded for %s", arg)
	}
	for _, p := range panes {
		where := p.TmuxPane
		if where == "" {
			where = "gone"
		}
		agent := p.Agent
		if agent == "" {
			agent = "no agent"
		}
		fmt.Printf("pane %s (%s, window %s, %s): %s", p.ID.DisplayID(), where, p.Window, agent, status.Describe(p.Status, p.Reason))
		if !p.StatusSince.IsZero() {
			fmt.Printf(" since %s", p.StatusSince.Local().Format("Jan 2 15:04:05"))
		}
		fmt.Println()
		events, _ := status.Events(st, p.ID, 15)
		for _, e := range events {
			fmt.Printf("  %s  %-6s %s → %s\n", e.At.Local().Format("Jan 2 15:04:05"), e.Source,
				status.Describe(e.From, ""), status.Describe(e.To, e.Reason))
		}
	}
	return nil
}

// RunTmuxInit is `wisp tmux-init`, run from tmux.conf with
// `run-shell "wisp tmux-init"`. It sets up what status needs: pane ids for
// windows and splits you add, focus tracking, the 5-second redraw, the
// window icons, the queue on the right of the status bar, prefix + N, and
// prefix + s for the picker.
// It's safe to run again. Agents may run it: it sets only wisp's own fixed
// hooks and keys, and refusing it would stop tmux setting up on a server
// started under Claude Code.
func RunTmuxInit(args []string) error {
	if cfg, err := config.Load(); err == nil {
		startPurge(cfg) // finishes deletions a remove left unfinished
	}
	ws := shellQuote(process.Self())
	option := func(name, value string) func() error {
		return func() error { return tmux.SetGlobalOption(name, value) }
	}
	hook := func(name, command string) func() error {
		return func() error { return tmux.SetGlobalHook(name, command) }
	}
	// The steps run in order, and the first failure stops them.
	steps := []func() error{
		option("focus-events", "on"),
		option("status-interval", "5"),
		hook("after-new-window[90]", `run-shell -b "`+ws+` pane register #{pane_id}"`),
		hook("after-split-window[90]", `run-shell -b "`+ws+` pane register #{pane_id}"`),
		hook("pane-focus-in[90]", `run-shell -b "`+ws+` pane seen #{pane_id}"`),
		hook("client-session-changed[90]", `run-shell -b "`+ws+` pane seen #{pane_id}"`),
		hook("session-window-changed[90]", `run-shell -b "`+ws+` pane seen #{pane_id}"`),
		func() error { return tmux.BindRunShell("N", withoutAgentVars(ws+" jump")) },
	}
	// Snapshots are saved at once when windows and panes come, go or are
	// renamed; the 5-second check catches the rest.
	for _, h := range []string{"after-new-window", "after-split-window", "after-kill-pane", "pane-exited", "window-renamed", "window-unlinked", "after-select-layout"} {
		steps = append(steps, hook(h+"[91]", `run-shell -b "`+ws+` snapshot"`))
	}
	const icon = "#{?@ws_icon,#{@ws_icon} ,}"
	for _, opt := range []string{"window-status-format", "window-status-current-format"} {
		steps = append(steps, func() error {
			cur, _ := tmux.ShowGlobalOption(opt)
			if strings.Contains(cur, "@ws_icon") {
				return nil
			}
			return tmux.SetGlobalOption(opt, icon+cur)
		})
	}
	steps = append(steps,
		func() error {
			right, _ := tmux.ShowGlobalOption("status-right")
			if strings.Contains(right, "status-line") {
				return nil
			}
			return tmux.SetGlobalOption("status-right", "#("+ws+" status-line)"+right)
		},
		func() error {
			if n, _ := tmux.ShowGlobalOption("status-right-length"); atoi(n) < 120 {
				return tmux.SetGlobalOption("status-right-length", "120")
			}
			return nil
		},
	)
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	replaceForeignPicker()
	removeOldPicker()
	return tmux.Source(pickBinding(ws))
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

// learnAgent catches wisp up on a Claude it has heard nothing from, such as
// one started before the hooks: it gives the pane an agent if it has none,
// reads the conversation, for the picker, and records how to resume it. An
// agent whose conversation wisp knows is left to its hooks. proc gives a
// process's command line and start time.
func learnAgent(st *sqlite.Store, paneID pane.ID, taskID qid.Qid, a claude.Agent, projectsDir string, proc func(pid int) ([]string, string)) {
	if a.SessionID == "" {
		return
	}
	// In a pane with no open agent, how it started is unknown: as a resume
	// of its conversation, an ended agent's conversation brings that agent
	// back.
	if _, err := agent.Start(st, paneID, taskID, "claude", agent.SourceCheck, a.SessionID); err != nil {
		logErr("starting the agent of "+string(paneID), err)
		return
	}
	known, err := agent.Get(st, paneID)
	if err != nil {
		return
	}
	if known.SessionID == a.SessionID {
		// No record yet, unless the agent cleared its own: that stays.
		if !agent.HasResume(st, paneID) && !agent.ResumeDeclined(st, paneID) {
			recordRunning(st, paneID, a, proc)
		}
		return
	}
	info := agent.Info{SessionID: a.SessionID}
	if path := claude.FindTranscript(projectsDir, a.SessionID, a.Cwd); path != "" {
		t := claude.ReadTranscript(path)
		info.TranscriptPath = path
		info.Title, info.Recap, info.RecapAt = t.Title, t.Recap, t.RecapAt
		info.LastPrompt, info.LastReply = t.LastPrompt, t.LastReply
	}
	logErr("recording the conversation", conversation.New(st, paneID, info))
	recordRunning(st, paneID, a, proc)
}

// recordRunning records a running Claude's resume command from its
// process's command line.
func recordRunning(st *sqlite.Store, paneID pane.ID, a claude.Agent, proc func(pid int) ([]string, string)) {
	args, started := proc(a.PID)
	if cmd, ok := claudeh.ClaudeResume(args, a.SessionID); ok && len(args) > 0 {
		logErr("recording the resume command", agent.SetResume(st, paneID, agent.Resume{Command: cmd, Cwd: a.Cwd, OwnerPID: a.PID, OwnerStarted: started}))
	}
}
