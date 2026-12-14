package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/gateway/launchd"
	"wisp/lib/gateway/process"
)

const (
	daemonWait    = 2 * time.Second // how long a command waits for wispd after kicking launchd
	daemonLogTail = 20              // log lines a command shows when wispd doesn't answer
	kickEvery     = 2 * time.Second // the hooks kick launchd at most this often
)

// reach is how a command reaches wispd: its files, how launchd starts or
// restarts it and what launchd runs, and how long the command waits.
type reach struct {
	paths  client.Paths
	launch client.Launcher
	wait   time.Duration
}

// defaultReach is wispd in the state folder, run by launchd, waited for 2 s.
func defaultReach() (reach, error) {
	p, err := client.DefaultPaths()
	if err != nil {
		return reach{}, err
	}
	uid := os.Getuid()
	return reach{
		paths: p,
		launch: client.Launcher{
			Kick:     func() error { return launchd.Kickstart(uid, launchd.Label) },
			Restart:  func() error { return launchd.Restart(uid, launchd.Label) },
			Program:  launchdProgram(uid),
			Self:     process.Self(),
			Replaced: selfReplaced,
		},
		wait: daemonWait,
	}, nil
}

// selfAtStart is this wisp's executable as the process started (the
// package's init, before main), compared as wispd's watch compares it
// (process.FileID); ok is false when it couldn't be read.
var selfAtStart, selfReadAtStart = func() (process.FileID, bool) {
	id, err := process.FileIDOf(process.Self())
	return id, err == nil
}()

// selfReplaced reports whether this wisp's executable is no longer the
// file it started from (selfAtStart): an install put another build in its
// place, whatever time it kept, or is putting it there, the file gone
// for now. Unread at start, it can't tell: false.
func selfReplaced() bool {
	if !selfReadAtStart {
		return false
	}
	id, err := process.FileIDOf(process.Self())
	return err != nil || id != selfAtStart
}

// launchdProgram reads the wisp launchd runs as wispd from launchctl print:
// "" when the agent isn't loaded.
func launchdProgram(uid int) func() (string, error) {
	return func() (string, error) {
		st, err := launchd.Status(uid, launchd.Label)
		return st.Program, err
	}
}

// daemon returns a client of a wispd running this build: Ensure with
// launchd.Kickstart and 2 s; on failure, the error of Decision 1.
func daemon(ctx context.Context) (*client.Client, error) {
	r, err := defaultReach()
	if err != nil {
		return nil, errs.New(errs.Internal, "%w", err)
	}
	return r.daemon(ctx)
}

// daemon returns a client of r's wispd once it answers with this build.
func (r reach) daemon(ctx context.Context) (*client.Client, error) {
	return r.ensure(ctx, "cli")
}

// ensure is daemon for a client of the kind given: cli, or picker.
func (r reach) ensure(ctx context.Context, kind string) (*client.Client, error) {
	c := client.New(r.paths.Socket, client.WithKind(kind))
	if _, err := c.Ensure(ctx, r.launch, r.wait); err != nil {
		return nil, r.failed(err)
	}
	return c, nil
}

// failed is a command's error when wispd can't be reached: not installed, no
// launchd, on another build that a restart won't change, or not answering,
// with the end of its log.
func (r reach) failed(err error) error {
	var stale *client.StaleError
	switch {
	case errors.Is(err, launchd.ErrNotInstalled):
		return errs.New(errs.Internal, "%w", explained{"wispd isn't installed: wisp install-hooks installs it", err})
	case errors.Is(err, launchd.ErrNoLaunchctl):
		return errs.New(errs.Internal, "%w", explained{"wispd isn't running: start it with wisp _daemon", err})
	case errors.As(err, &stale):
		return errs.New(errs.Internal, "%w", err)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, client.ErrUnavailable):
		return err
	}
	var tail strings.Builder
	printLogTail(&tail, r.paths.Log, daemonLogTail)
	return errs.New(errs.Internal, "wispd isn't answering (%w); the end of %s:\n%s", err, r.paths.Log, strings.TrimSuffix(tail.String(), "\n"))
}

// explained is an error that says text in place of err, and still is err.
type explained struct {
	text string
	err  error
}

func (e explained) Error() string { return e.text }
func (e explained) Unwrap() error { return e.err }

// detachedKick has launchd start wispd, without waiting for launchctl.
func detachedKick() error { return launchd.KickDetached(os.Getuid(), launchd.Label) }

// kickQuietly is the kick (detachedKick) of the hooks, the picker and Tab
// completion: at most once every 2 s by the mtime of spool/kicked, now
// being the time. It never fails its caller: its errors, the picker's and
// completion's too, are logged to hook.log.
func kickQuietly(p client.Paths, kick func() error, now time.Time) {
	marker := filepath.Join(p.Spool, "kicked")
	if fi, err := os.Stat(marker); err == nil {
		if since := now.Sub(fi.ModTime()); since >= 0 && since < kickEvery {
			return
		}
	}
	logErr("note the kick in "+marker, touch(marker, now))
	logErr("kick wispd", kick())
}

// touch makes path, and its folder, and sets its mtime to at.
func touch(path string, at time.Time) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	return os.Chtimes(path, at, at)
}
