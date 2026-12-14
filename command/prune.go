package command

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"text/tabwriter"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/prune"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
	"wisp/lib/wire"
)

// pruneCandidate is a worktree wisp prune offers to put away: wispd's
// plan of it, and what measure found.
type pruneCandidate struct {
	wire.PruneCandidate
	dirty, unpushed int
	checkErr        error // git couldn't count them
	sizeKB          int64
}

const pruneUsage = "usage: wisp prune [--yes] [--older-than <days, or 8w>]"

// errPruneStopped ends wisp prune, quietly: a signal came during an
// answer.
var errPruneStopped = errs.Quiet(errs.Internal)

// RunPrune is `wisp prune [--yes] [--older-than <days>]`: it lists the
// worktrees with no session untouched for 30 days, archived or not, and
// the records whose worktree is gone, with what removing each would lose.
// With --yes it asks about each in turn: archive, remove or skip. Agents
// may run it.
//
// wispd plans it (GET /v1/prune), reading git for each worktree; this
// measures each candidate's unsaved work and disk use, which only shows.
// Each answer is an archive or a remove run in wispd (pruneAnswer), which
// checks it as the caller, as wisp archive or wisp remove would. wispd
// never prunes on its own.
func RunPrune(args []string) error {
	args, yes := takeFlag(args, "--yes")
	age := task.DormantAfter
	for i := 0; i < len(args); i++ {
		if args[i] == "--older-than" && i+1 < len(args) {
			d, err := parseAge(args[i+1])
			if err != nil {
				return err
			}
			age = d
			args = append(args[:i], args[i+2:]...)
			i--
		}
	}
	if len(args) > 0 {
		return errs.UsageText(pruneUsage)
	}

	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	var plan wire.PrunePlan
	path := wire.PathPrune + "?older-than=" + strconv.Itoa(int(age/(24*time.Hour)))
	if err := c.Do(ctx, client.StartBudget, http.MethodGet, path, nil, &plan); err != nil {
		return fromWire(err)
	}
	if len(plan.Candidates) == 0 {
		fmt.Printf("wisp: nothing untouched for %s\n", days(age))
		return nil
	}
	cands := make([]pruneCandidate, len(plan.Candidates))
	for i, p := range plan.Candidates {
		cands[i].PruneCandidate = p
	}
	measure(cands)
	printCandidates(os.Stdout, cands, time.Now())
	if !yes {
		fmt.Println("\nA dry run: wisp prune --yes asks about each, to archive, remove or skip it.")
		return nil
	}
	fmt.Println()
	return askEach(os.Stdin, os.Stdout, cands, func(verb string, cand pruneCandidate) error {
		return pruneAnswer(ctx, c, pruneArgs(verb, cand))
	})
}

// pruneArgs is the wisp command an answer is: a task is archived whole,
// and one repo's worktree is removed.
func pruneArgs(verb string, c pruneCandidate) []string {
	if verb == "archive" {
		return []string{"archive", c.Task}
	}
	return []string{verb, c.Worktree}
}

// pruneAnswer runs wisp args… (pruneArgs) in wispd, its request built as
// that command builds it (archiveRequest, removeRequest), and watches its
// run into a buffer: it says nothing when the run succeeds, and is wisp
// <args>: and the last line the command would have said when it fails. A
// signal while it runs goes to the run, as the command's would (Decision
// 29); once the run is done with, it ends wisp prune (errPruneStopped),
// saying only that a run goes on unwatched.
func pruneAnswer(ctx context.Context, c *client.Client, args []string) error {
	path, in, err := answerRequest(args)
	if err != nil {
		return err
	}
	sigs := make(chan os.Signal, 4)
	stop := notifySignals(sigs)
	toRun := make(chan os.Signal, 4)
	var signalled atomic.Bool
	relayed := make(chan struct{})
	go func() {
		defer close(relayed)
		for sig := range sigs {
			signalled.Store(true)
			select {
			case toRun <- sig:
			default:
			}
		}
	}()
	var out bytes.Buffer
	_, stopped, err := runThroughWispdTo(ctx, c, path, in, toRun, &out, &out)
	stop()
	close(sigs) // no signal comes once stop returns
	<-relayed
	if signalled.Load() {
		if e, ok := errors.AsType[*errs.Error](err); stopped && ok && !e.Quiet {
			fmt.Fprintln(os.Stderr, "wisp:", err) // the run goes on: say where
		}
		return errPruneStopped
	}
	if err == nil {
		return nil
	}
	said := out.String()
	// What the command would have said last, as it exited (apps/cli's
	// Message): nothing more for a quiet error.
	if e, ok := err.(*errs.Error); !ok || !e.Quiet {
		said += "wisp: " + err.Error() + "\n"
	}
	return fmt.Errorf("wisp %s: %s", strings.Join(args, " "), lastLine(said))
}

// answerRequest is wisp args…'s path and request, an answer's archive or
// remove.
func answerRequest(args []string) (string, any, error) {
	if args[0] == "archive" {
		in, err := archiveRequest(args[1:])
		return wire.PathArchiveTask, in, err
	}
	in, err := removeRequest(args[1:])
	return wire.PathRemoveTask, in, err
}

// measure reads each candidate's unsaved work and disk use, a few at once:
// du is slow on worktrees full of node_modules.
func measure(cands []pruneCandidate) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i := range cands {
		c := &cands[i]
		if c.State == prune.Gone {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c.dirty, c.unpushed, c.checkErr = gitUnsaved(c.Path)
			if out, err := process.DiskKB(c.Path); err == nil {
				if f := strings.Fields(string(out)); len(f) > 0 {
					c.sizeKB, _ = strconv.ParseInt(f[0], 10, 64)
				}
			}
		}()
	}
	wg.Wait()
}

func printCandidates(out io.Writer, cands []pruneCandidate, now time.Time) {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "WORKTREE\tSTATE\tIDLE\tWORK\tDISK")
	for _, c := range cands {
		idle := "-"
		if !c.Idle.IsZero() {
			idle = days(now.Sub(c.Idle))
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", c.Worktree, c.State, idle, workLine(c), aboutSize(c.sizeKB))
	}
	w.Flush()
	fmt.Fprintln(out, "Disk is what du counts; pnpm's shared files make it more than removing frees.")
}

func workLine(c pruneCandidate) string {
	if c.checkErr != nil {
		return "couldn't check: " + c.checkErr.Error()
	}
	var parts []string
	if c.dirty > 0 {
		parts = append(parts, fmt.Sprintf("%d uncommitted", c.dirty))
	}
	if c.unpushed > 0 {
		parts = append(parts, fmt.Sprintf("%d unpushed", c.unpushed))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

// askEach asks about each candidate in turn. Removing goes through wisp
// remove's checks: prune never forces, so a worktree with work on it can
// only be archived or skipped here. An answer that ends prune
// (errPruneStopped) stops the asking there, and is its error; any other
// failure is said, and the next is asked about.
func askEach(in io.Reader, out io.Writer, cands []pruneCandidate, act func(verb string, c pruneCandidate) error) error {
	r := bufio.NewReader(in)
	for _, c := range cands {
		name := c.Worktree
		for {
			opts := "[a]rchive, [r]emove, [s]kip"
			if c.Archived || c.State == prune.Gone {
				opts = "[r]emove, [s]kip"
			}
			fmt.Fprintf(out, "%s (%s, %s): %s? ", name, c.State, workLine(c), opts)
			line, err := r.ReadString('\n')
			answer := strings.TrimSpace(strings.ToLower(line))
			if err != nil && answer == "" {
				fmt.Fprintln(out)
				return nil
			}
			verb := ""
			switch answer {
			case "a":
				if !c.Archived && c.State != prune.Gone {
					verb = "archive"
				}
			case "r":
				if c.dirty > 0 || c.unpushed > 0 || c.checkErr != nil {
					fmt.Fprintf(out, "wisp: won't remove %s: it has %s (wisp remove --force does)\n", name, workLine(c))
					continue
				}
				verb = "remove"
			case "s", "":
				verb = "skip"
			}
			if verb == "" {
				continue
			}
			if verb != "skip" {
				switch err := act(verb, c); {
				case errors.Is(err, errPruneStopped):
					return err
				case err != nil:
					fmt.Fprintf(out, "wisp: %v\n", err)
				}
			}
			break
		}
	}
	return nil
}

// parseAge reads --older-than: days, as 45 or 45d, or weeks, as 8w.
func parseAge(s string) (time.Duration, error) {
	unit := 24 * time.Hour
	n := s
	switch {
	case strings.HasSuffix(s, "w"):
		unit, n = 7*24*time.Hour, strings.TrimSuffix(s, "w")
	case strings.HasSuffix(s, "d"):
		n = strings.TrimSuffix(s, "d")
	}
	v, err := strconv.Atoi(n)
	if err != nil || v <= 0 {
		return 0, errs.New(errs.Usage, "--older-than takes days (45 or 45d) or weeks (8w), not %q", s)
	}
	return time.Duration(v) * unit, nil
}

func days(d time.Duration) string {
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// aboutSize shows a du size in KB, rounded: it's only a guide.
func aboutSize(kb int64) string {
	switch {
	case kb <= 0:
		return "-"
	case kb < 1024:
		return fmt.Sprintf("about %d KB", kb)
	case kb < 1024*1024:
		return fmt.Sprintf("about %d MB", kb/1024)
	}
	return fmt.Sprintf("about %.1f GB", float64(kb)/(1024*1024))
}
