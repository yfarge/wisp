package snapshot

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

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

// StartTimes reads when each process started, in UTC and the C locale, so
// a reused pid isn't mistaken for the agent that had it, and a change of
// time zone or language doesn't make every agent look like another
// process. A process ps doesn't list has none.
func StartTimes(pids []int) map[int]string {
	m := map[int]string{}
	if len(pids) == 0 {
		return m
	}
	ids := make([]string, len(pids))
	for i, p := range pids {
		ids[i] = strconv.Itoa(p)
	}
	out, _ := process.StartTimes(ids)
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		m[pid] = strings.Join(f[1:], " ")
	}
	return m
}

// StartLayout is how ps prints lstart, with its spaces collapsed.
const StartLayout = "Mon Jan 2 15:04:05 2006"

// SameStart reports whether a recorded start time is now's, a UTC start
// time from StartTimes. Records from before start times were UTC hold
// local time, and match when they're the same moment.
func SameStart(recorded, now string) bool {
	if recorded == now {
		return true
	}
	t, err := time.ParseInLocation(StartLayout, now, time.UTC)
	return err == nil && t.In(time.Local).Format(StartLayout) == recorded
}

// StartOf is when process pid started, from ps, to the second, in UTC. A
// process that doesn't run is an error: it has no start to compare.
func StartOf(pid int) (time.Time, error) {
	started, err := process.Started(pid)
	if err != nil {
		return time.Time{}, err
	}
	if started == "" {
		return time.Time{}, fmt.Errorf("process %d isn't running", pid)
	}
	return ParseStart(started)
}

// ParseStart reads a start time as ps prints lstart in UTC and the C
// locale: "Mon Dec  4 10:00:00 2026", its spaces as ps pads them.
func ParseStart(lstart string) (time.Time, error) {
	return time.ParseInLocation(StartLayout, strings.Join(strings.Fields(lstart), " "), time.UTC)
}
