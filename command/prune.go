package command

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/tmux"
)

// pruneCandidate is a worktree wisp prune offers to put away.
type pruneCandidate struct {
	w               *task.Worktree
	state           string // dormant, archived, worktree gone
	idle            time.Time
	dirty, unpushed int
	checkErr        error // git couldn't count them
	sizeKB          int64
}

const pruneUsage = "usage: wisp prune [--yes] [--older-than <days, or 8w>]"

// RunPrune is `wisp prune [--yes] [--older-than <days>]`: it lists the
// worktrees with no session untouched for 30 days, archived or not, and
// the records whose worktree is gone, with what removing each would lose.
// With --yes it asks about each in turn: archive, remove or skip. Agents
// may run it: each answer runs wisp archive or wisp remove, which follow
// the scope table.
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

	st, err := openStore()
	if err != nil {
		return err
	}
	all, err := task.List(st)
	st.Close()
	if err != nil {
		return err
	}
	live := map[string]bool{}
	if out, err := tmux.ListSessions("#{session_name}"); err == nil {
		for _, s := range strings.Split(out, "\n") {
			live[s] = true
		}
	}
	cands := pruneCandidates(all, live, func(p string) time.Time { return worktree.LastCommit(context.Background(), p) }, worktree.IsWorktree, time.Now(), age)
	if len(cands) == 0 {
		fmt.Printf("wisp: nothing untouched for %s\n", days(age))
		return nil
	}
	measure(cands)
	printCandidates(os.Stdout, cands, time.Now())
	if !yes {
		fmt.Println("\nA dry run: wisp prune --yes asks about each, to archive, remove or skip it.")
		return nil
	}
	fmt.Println()
	askEach(os.Stdin, os.Stdout, cands, func(verb string, c pruneCandidate) error {
		return runWs(pruneArgs(verb, c.w)...)
	})
	return nil
}

// pruneArgs is the wisp command prune runs for an answer: a task is
// archived whole, and one repo's worktree is removed.
func pruneArgs(verb string, w *task.Worktree) []string {
	if verb == "archive" {
		return []string{"archive", w.SessionName()}
	}
	return []string{verb, w.Address()}
}

// pruneCandidates picks the worktrees with no session whose last activity
// or commit is older than age, and those whose worktree is gone.
func pruneCandidates(all []*task.Worktree, live map[string]bool, lastCommit func(string) time.Time, isWorktree func(string) bool, now time.Time, age time.Duration) []pruneCandidate {
	var out []pruneCandidate
	for _, w := range all {
		if live[w.SessionName()] {
			continue
		}
		if !isWorktree(w.Path) {
			out = append(out, pruneCandidate{w: w, state: "worktree gone", idle: w.LastActivity})
			continue
		}
		commit := lastCommit(w.Path)
		if !task.Dormant(now, age, false, w.LastActivity, commit) {
			continue
		}
		idle := w.LastActivity
		if commit.After(idle) {
			idle = commit
		}
		state := "dormant"
		if w.Archived {
			state = "archived"
		}
		out = append(out, pruneCandidate{w: w, state: state, idle: idle})
	}
	return out
}

// measure reads each candidate's unsaved work and disk use, a few at once:
// du is slow on worktrees full of node_modules.
func measure(cands []pruneCandidate) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i := range cands {
		c := &cands[i]
		if c.state == "worktree gone" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c.dirty, c.unpushed, c.checkErr = gitUnsaved(c.w.Path)
			if out, err := process.DiskKB(c.w.Path); err == nil {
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
		if !c.idle.IsZero() {
			idle = days(now.Sub(c.idle))
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", c.w.Address(), c.state, idle, workLine(c), aboutSize(c.sizeKB))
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
// only be archived or skipped here.
func askEach(in io.Reader, out io.Writer, cands []pruneCandidate, act func(verb string, c pruneCandidate) error) {
	r := bufio.NewReader(in)
	for _, c := range cands {
		name := c.w.Address()
		for {
			opts := "[a]rchive, [r]emove, [s]kip"
			if c.w.Archived || c.state == "worktree gone" {
				opts = "[r]emove, [s]kip"
			}
			fmt.Fprintf(out, "%s (%s, %s): %s? ", name, c.state, workLine(c), opts)
			line, err := r.ReadString('\n')
			answer := strings.TrimSpace(strings.ToLower(line))
			if err != nil && answer == "" {
				fmt.Fprintln(out)
				return
			}
			verb := ""
			switch answer {
			case "a":
				if !c.w.Archived && c.state != "worktree gone" {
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
				if err := act(verb, c); err != nil {
					fmt.Fprintf(out, "wisp: %v\n", err)
				}
			}
			break
		}
	}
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
