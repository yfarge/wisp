package command

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"wisp/lib/common/paths"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/gateway/process"
)

// stopListeners stops the processes listening in a number's port block
// that run in one of folders: the removed task's folder, and the removed
// worktree's path for a worktree of the old layout. A process listening
// there that runs anywhere else isn't the task's, so it keeps running.
func stopListeners(number int, taskName string, folders []string) {
	first, last := ports.Block(number)
	out, err := process.Listening(first)
	if err != nil {
		return // nothing listens
	}
	var pids []string
	for _, f := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(f); err == nil && pid > 1 && pid != os.Getpid() {
			pids = append(pids, f)
		}
	}
	if len(pids) == 0 {
		return
	}
	// lsof fails for any pid that has exited meanwhile, and still lists
	// the rest.
	cwds, _ := process.Cwds(pids)
	stop := listenersToStop(parseCwds(cwds), folders)
	for _, f := range pids {
		pid, _ := strconv.Atoi(f)
		if !slices.Contains(stop, pid) {
			fmt.Fprintf(os.Stderr, "wisp: left process %d running on ports %d–%d: it isn't in %s\n", pid, first, last, taskName)
			continue
		}
		if syscall.Kill(pid, syscall.SIGTERM) == nil {
			fmt.Printf("wisp: stopped process %d, listening on ports %d–%d\n", pid, first, last)
		}
	}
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

// parseCwds reads process.Cwds's output, lsof's -F fields: a p line names
// a pid, and the n line after it is that pid's working folder.
func parseCwds(out []byte) map[int]string {
	cwds := map[int]string{}
	pid := 0
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "p"):
			pid, _ = strconv.Atoi(line[1:])
		case strings.HasPrefix(line, "n") && pid > 0:
			cwds[pid] = line[1:]
		}
	}
	return cwds
}
