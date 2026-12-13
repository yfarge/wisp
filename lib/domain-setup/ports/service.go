package ports

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"wisp/lib/common/paths"
	"wisp/lib/common/qid"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
)

// The services wisp remove calls. Each checks the policy first, as the
// caller ctx carries (actor.With), and refuses with no caller
// (check.ErrNoCaller).

// FreeIn gives the task taskID's block back in tx (Free), as its last
// worktree goes. It checks task/remove on the task.
func FreeIn(ctx context.Context, tx sqlite.Execer, taskID qid.Qid) error {
	if err := check.Check(ctx, "task", "remove", check.Facts{Task: string(taskID)}); err != nil {
		return err
	}
	return Free(tx, taskID)
}

// listening is process.Listening; a test replaces it.
var listening = process.Listening

// StopListeners stops the processes listening in number's block that run
// in one of folders: the removed task's folder, each removed worktree's
// path, and the trash entry each moved to, where a process started in the
// worktree runs once it is in the trash. A process listening there that
// runs anywhere else isn't the task's, so it keeps running, and a line on
// the run's stderr says so, naming the task taskName; each it stops, a
// line on the run's stdout (package stdio). A number of 0 or less is no
// block: nothing is looked for. It checks task/remove on the task taskID;
// past that it is best effort, so the only error is a refusal.
func StopListeners(ctx context.Context, taskID qid.Qid, number int, taskName string, folders []string) error {
	if err := check.Check(ctx, "task", "remove", check.Facts{Task: string(taskID)}); err != nil {
		return err
	}
	if number <= 0 {
		return nil
	}
	first, last := Block(number)
	out, err := listening(first)
	if err != nil {
		return nil // nothing listens
	}
	var pids []string
	for _, f := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(f); err == nil && pid > 1 && pid != os.Getpid() {
			pids = append(pids, f)
		}
	}
	if len(pids) == 0 {
		return nil
	}
	// lsof fails for any pid that has exited meanwhile, and still lists
	// the rest.
	cwds, _ := process.Cwds(pids)
	stop := listenersToStop(process.ParseCwds(cwds), folders)
	for _, f := range pids {
		pid, _ := strconv.Atoi(f)
		if !slices.Contains(stop, pid) {
			fmt.Fprintf(stdio.Stderr(ctx), "wisp: left process %d running on ports %d–%d: it isn't in %s\n", pid, first, last, taskName)
			continue
		}
		if syscall.Kill(pid, syscall.SIGTERM) == nil {
			fmt.Fprintf(stdio.Stdout(ctx), "wisp: stopped process %d, listening on ports %d–%d\n", pid, first, last)
		}
	}
	return nil
}

// listenersToStop is the pids, in order, whose working folder is one of
// folders or inside one. Empty folders and / match nothing.
func listenersToStop(pidCwds map[int]string, folders []string) []int {
	var roots []string
	for _, f := range folders {
		if f == "" {
			continue
		}
		if r := paths.Real(f); r != string(os.PathSeparator) {
			roots = append(roots, r)
		}
	}
	var stop []int
	for pid, cwd := range pidCwds {
		if cwd == "" {
			continue
		}
		cwd = paths.Real(cwd)
		for _, root := range roots {
			if cwd == root || paths.Inside(cwd, root) {
				stop = append(stop, pid)
				break
			}
		}
	}
	slices.Sort(stop)
	return stop
}
