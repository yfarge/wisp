package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/spool"
	"wisp/lib/common/errs"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/launchd"
	"wisp/lib/gateway/process"
	"wisp/lib/wire"
)

const daemonUsage = "usage: wisp daemon install [--dry-run] | uninstall | status | logs [-n N] [-f]"

const (
	installLogTail = 20                     // log lines install shows when it doesn't
	statusLogTail  = 10                     // log lines status shows for a daemon that's down
	logsTail       = 50                     // wisp daemon logs' default -n
	followEvery    = 250 * time.Millisecond // how often logs -f looks for new lines
)

// Seams the tests replace. The wisp the plist runs is a parameter: self.
var (
	// daemonUp asks the daemon on p's socket for its version, within client.ProbeBudget.
	daemonUp = func(ctx context.Context, p client.Paths) (wire.Version, error) {
		return client.New(p.Socket, client.WithKind("cli")).Check(ctx, client.ProbeBudget)
	}
	// daemonNow is the time status reads the daemon's uptime against.
	daemonNow = time.Now
)

// RunDaemon handles `wisp daemon install [--dry-run] | uninstall | status | logs [-n N] [-f]`.
// daemonMain has already said what failed, so a failure is quiet.
func RunDaemon(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if daemonMain(ctx, args, os.Stdout, os.Stderr) != 0 {
		return errs.Quiet(errs.Internal)
	}
	return nil
}

func daemonMain(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return daemonMainWith(ctx, args, stdout, stderr, client.DefaultReach, process.Self())
}

// daemonMainWith is daemonMain reaching wispd as reachFn says, with self
// the wisp the plist runs.
func daemonMainWith(ctx context.Context, args []string, stdout, stderr io.Writer, reachFn func() (client.Reach, error), self string) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, daemonUsage)
		return 1
	}
	switch args[0] {
	case "install":
		return daemonInstall(ctx, args[1:], stdout, stderr, reachFn, self)
	case "uninstall":
		return daemonUninstall(args[1:], stdout, stderr)
	case "status":
		return daemonStatus(ctx, args[1:], stdout, stderr, self)
	case "logs":
		return daemonLogs(ctx, args[1:], stdout, stderr)
	}
	fmt.Fprintln(stderr, daemonUsage)
	return 1
}

// daemonSetup is what install, uninstall and status work from.
type daemonSetup struct {
	paths client.Paths
	plist string // the launch agent's plist
	uid   int
}

func loadDaemonSetup() (daemonSetup, error) {
	paths, err := client.DefaultPaths()
	if err != nil {
		return daemonSetup{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return daemonSetup{}, fmt.Errorf("find the home folder: %w", err)
	}
	return daemonSetup{paths: paths, plist: launchd.PlistPath(home), uid: os.Getuid()}, nil
}

// refuseDaemon prints the policy's refusal when an agent runs wisp daemon
// install or uninstall, and reports whether it did: the policy file's
// daemon/install covers both. The kind is enough, so it asks before the
// store is open.
func refuseDaemon(stderr io.Writer) bool {
	err := policycheck.CheckActor(caller(), "daemon", "install", policycheck.Facts{})
	if err == nil {
		return false
	}
	fmt.Fprintf(stderr, "wisp: %v\n", err)
	return true
}

// daemonEnv is the daemon's environment in the plist: PATH, and
// XDG_STATE_HOME, WISP_TMUX_SOCKET and TMUX_TMPDIR when set. XDG_STATE_HOME
// must go along, or the daemon's socket would be somewhere other than the
// client's. TMUX_TMPDIR must too, or the daemon's tmux would ask a server
// other than the user's, and every task would read as not running.
//
// wispd posts the notes and runs the status check, which read these from
// your terminal, so they go along too when set (F14): __CFBundleIdentifier,
// the terminal a click on a note brings forward; WISP_NOTIFIER and
// WISP_NOTIFIER_APP, how notes are posted; and CLAUDE_CONFIG_DIR, where the
// check finds Claude's conversations. Nothing else goes in, so an agent's
// variables (actor.AgentVars) stay out.
func daemonEnv(getenv func(string) string) map[string]string {
	env := map[string]string{"PATH": getenv("PATH")}
	for _, k := range []string{"XDG_STATE_HOME", "WISP_TMUX_SOCKET", "TMUX_TMPDIR",
		"__CFBundleIdentifier", "WISP_NOTIFIER", "WISP_NOTIFIER_APP", "CLAUDE_CONFIG_DIR"} {
		if v := getenv(k); v != "" {
			env[k] = v
		}
	}
	return env
}

func daemonInstall(ctx context.Context, args []string, stdout, stderr io.Writer, reachFn func() (client.Reach, error), self string) int {
	dryRun := false
	for _, a := range args {
		if a != "--dry-run" {
			fmt.Fprintln(stderr, "usage: wisp daemon install [--dry-run]")
			return 1
		}
		dryRun = true
	}
	if !dryRun && refuseDaemon(stderr) {
		return 1
	}
	if !dryRun {
		r, err := reachFn()
		if err != nil {
			fmt.Fprintf(stderr, "wisp: %v\n", err)
			return 1
		}
		if installDaemon(ctx, r, stdout, stderr) != nil {
			return 1
		}
		return 0
	}
	s, plist, err := daemonPlist(self)
	if err != nil {
		fmt.Fprintf(stderr, "wisp: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "wisp: would write %s:\n%s\nwisp: would run:\n", s.plist, plist)
	for _, c := range launchd.InstallCommands(s.uid, launchd.Label, s.plist, true) {
		line := "  launchctl " + strings.Join(c, " ")
		if c[0] == "bootout" {
			line += "   # only when it's loaded; install then waits for launchd to unload it"
		}
		fmt.Fprintln(stdout, line)
	}
	return 0
}

// daemonPlist is the launch agent's setup and the plist to write, for the
// wisp at self.
func daemonPlist(self string) (daemonSetup, []byte, error) {
	s, err := loadDaemonSetup()
	if err != nil {
		return s, nil, err
	}
	if err := s.paths.Check(); err != nil {
		return s, nil, err
	}
	plist, err := launchd.Plist(launchd.Job{
		Label:   launchd.Label,
		Program: self,
		Args:    []string{"_daemon"},
		Env:     daemonEnv(os.Getenv),
		LogPath: s.paths.Log,
	})
	return s, plist, err
}

// installDaemon writes wispd's plist, has launchd load it (replacing a loaded
// one), and waits for a wispd of this build to answer. It says what happened;
// on failure it has said why, and returns a quiet error. The callers check
// whether an agent may do this.
func installDaemon(ctx context.Context, r client.Reach, stdout, stderr io.Writer) error {
	fail := func(format string, a ...any) error {
		fmt.Fprintf(stderr, "wisp: "+format+"\n", a...)
		return errs.Quiet(errs.Internal)
	}
	s, plist, err := daemonPlist(r.Launcher.Self)
	if err != nil {
		return fail("%v", err)
	}
	logs := filepath.Dir(s.paths.Log)
	if err := os.MkdirAll(logs, 0o700); err != nil {
		return fail("make %s: %v", logs, err)
	}
	if err := os.Chmod(logs, 0o700); err != nil {
		return fail("make %s private: %v", logs, err)
	}
	if err := launchd.Install(s.uid, launchd.Label, s.plist, plist); err != nil {
		return fail("install wispd's launch agent: %v", err)
	}
	fmt.Fprintf(stdout, "wisp: installed wispd's launch agent at %s\n", s.plist)

	// The wisp launchd runs is the plist's program, r.Launcher.Self.
	v, err := client.New(r.Paths.Socket, client.WithKind("cli")).Ensure(ctx, r.Launcher, r.Wait)
	var stale *client.StaleError
	switch {
	case errors.As(err, &stale):
		return fail("wispd answers, but can't serve this wisp: %v", stale)
	case err != nil:
		fmt.Fprintf(stderr, "wisp: wispd didn't answer within %s: %v\n", r.Wait, err)
		printLogTail(stderr, s.paths.Log, installLogTail)
		return errs.Quiet(errs.Internal)
	}
	fmt.Fprintf(stdout, "wisp: wispd is running build %s (pid %d) on %s\n", v.Build, v.PID, s.paths.Socket)
	return nil
}

func daemonUninstall(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: wisp daemon uninstall")
		return 1
	}
	if refuseDaemon(stderr) {
		return 1
	}
	s, err := loadDaemonSetup()
	if err != nil {
		fmt.Fprintf(stderr, "wisp: %v\n", err)
		return 1
	}
	if err := launchd.Uninstall(s.uid, launchd.Label, s.plist); err != nil {
		fmt.Fprintf(stderr, "wisp: uninstall wispd's launch agent: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "wisp: wispd's launch agent is uninstalled (%s)\n", s.plist)
	fmt.Fprintf(stdout, "wisp: its log (%s) and spool (%s) are kept\n", s.paths.Log, s.paths.Spool)
	return 0
}

func daemonStatus(ctx context.Context, args []string, stdout, stderr io.Writer, self string) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: wisp daemon status")
		return 1
	}
	s, err := loadDaemonSetup()
	if err != nil {
		fmt.Fprintf(stderr, "wisp: %v\n", err)
		return 1
	}

	if _, err := os.Stat(s.plist); err == nil {
		fmt.Fprintf(stdout, "plist:   %s\n", s.plist)
	} else {
		fmt.Fprintf(stdout, "plist:   %s (not installed)\n", s.plist)
	}

	st, stErr := launchd.Status(s.uid, launchd.Label)
	v, upErr := daemonUp(ctx, s.paths)
	var skew *client.SkewError
	errors.As(upErr, &skew)

	fmt.Fprintf(stdout, "launchd: %s\n", launchdSummary(st, stErr))
	// A skewed daemon's warning below says this too.
	if stErr == nil && st.Loaded && st.Program != "" && st.Program != self && skew == nil {
		fmt.Fprintf(stdout, "warning: %s\n", client.SkewAdvice(st.Program, self))
	}

	answered := upErr == nil || skew != nil
	if answered {
		up := "?"
		if !v.Started.IsZero() {
			up = daemonNow().Sub(v.Started).Round(time.Second).String()
		}
		fmt.Fprintf(stdout, "wispd:   build %s, pid %d, up %s, socket %s\n", v.Build, v.PID, up, s.paths.Socket)
		if skew != nil {
			fmt.Fprintf(stdout, "warning: %s; %s\n", skew.Summary(), client.SkewAdvice(st.Program, self))
		}
	} else {
		fmt.Fprintf(stdout, "wispd:   %v\n", upErr)
	}

	if c, ok, err := spoolCounts(s.paths.Spool); err != nil {
		fmt.Fprintf(stdout, "spool:   %v\n", err)
	} else if ok {
		fmt.Fprintf(stdout, "spool:   %d waiting, %d being written, %d bad (%s)\n", c.New, c.Tmp, c.Bad, s.paths.Spool)
	} else {
		fmt.Fprintf(stdout, "spool:   none yet (%s)\n", s.paths.Spool)
	}

	if answered {
		return 0
	}
	fmt.Fprintf(stdout, "\nlast %d lines of %s:\n", statusLogTail, s.paths.Log)
	printLogTail(stdout, s.paths.Log, statusLogTail)
	return 1
}

// spoolCounts counts the spool's files; ok is false when there's no spool
// yet. It only looks: status makes no folder and changes no mode.
func spoolCounts(dir string) (c spool.Counts, ok bool, err error) {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return c, false, nil
	}
	c, err = spool.CountIn(dir)
	return c, err == nil, err
}

func daemonLogs(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	n, follow := logsTail, false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-f":
			follow = true
		case "-n":
			if i+1 < len(args) {
				if v, err := strconv.Atoi(args[i+1]); err == nil && v >= 0 {
					n = v
					i++
					continue
				}
			}
			fallthrough
		default:
			fmt.Fprintln(stderr, "usage: wisp daemon logs [-n N] [-f]")
			return 1
		}
	}
	paths, err := client.DefaultPaths()
	if err != nil {
		fmt.Fprintf(stderr, "wisp: %v\n", err)
		return 1
	}

	data, err := os.ReadFile(paths.Log)
	if err != nil && (!follow || !errors.Is(err, os.ErrNotExist)) {
		fmt.Fprintf(stderr, "wisp: %v\n", err)
		return 1
	}
	for _, l := range lastLines(data, n) {
		fmt.Fprintln(stdout, l)
	}
	if !follow {
		return 0
	}
	followLog(ctx, paths.Log, int64(len(data)), stdout)
	return 0
}

// followLog prints what's written to path after offset, looking every
// followEvery, until ctx ends. A log that shrinks is read again from its start.
func followLog(ctx context.Context, path string, offset int64, w io.Writer) {
	t := time.NewTicker(followEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		fi, err := os.Stat(path)
		if err != nil {
			continue
		}
		if fi.Size() < offset {
			offset = 0
		}
		if fi.Size() == offset {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		n, _ := io.Copy(w, io.NewSectionReader(f, offset, fi.Size()-offset))
		_ = f.Close()
		offset += n
	}
}

// printLogTail prints the log's last n lines, indented, or why it can't.
func printLogTail(w io.Writer, path string, n int) {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(w, "  (no log: %v)\n", err)
		return
	}
	for _, l := range lastLines(data, n) {
		fmt.Fprintln(w, "  "+l)
	}
}

// lastLines is data's last n lines, without their newlines.
func lastLines(data []byte, n int) []string {
	text := strings.TrimSuffix(string(data), "\n")
	if text == "" || n <= 0 {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}
