package snapshot

import (
	"errors"
	"strconv"
	"strings"

	"wisp/lib/gateway/process"
)

// Procs lists every process with its parent, state and arguments, from ps.
func Procs() ([]Proc, error) {
	out, err := process.TableWithArgs()
	if err != nil {
		return nil, err
	}
	return ParseProcs(out)
}

// ParseProcs reads ps's "pid ppid stat args…" lines. A ps that lists no
// process failed too.
func ParseProcs(out []byte) ([]Proc, error) {
	var procs []Proc
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		procs = append(procs, Proc{PID: pid, PPID: ppid, Stat: f[2], Args: strings.Join(f[3:], " ")})
	}
	if len(procs) == 0 {
		return nil, errors.New("ps listed no processes")
	}
	return procs, nil
}

// Parents maps each process's pid to its parent's.
func Parents(procs []Proc) map[int]int {
	m := make(map[int]int, len(procs))
	for _, p := range procs {
		m[p.PID] = p.PPID
	}
	return m
}
