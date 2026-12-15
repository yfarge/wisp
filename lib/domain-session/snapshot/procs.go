package snapshot

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"wisp/lib/gateway/process"
)

// Procs lists every process with its parent, state and arguments, from ps.
func Procs() ([]Proc, error) { return ProcsContext(context.Background()) }

// ProcsContext is Procs, killing ps once ctx ends.
func ProcsContext(ctx context.Context) ([]Proc, error) {
	out, err := process.TableWithArgsContext(ctx)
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
func StartTimes(pids []int) map[int]string { return StartTimesContext(context.Background(), pids) }

// StartTimesContext is StartTimes, killing ps once ctx ends: then no
// process has a start time.
func StartTimesContext(ctx context.Context, pids []int) map[int]string {
	m := map[int]string{}
	if len(pids) == 0 {
		return m
	}
	ids := make([]string, len(pids))
	for i, p := range pids {
		ids[i] = strconv.Itoa(p)
	}
	out, _ := process.StartTimesContext(ctx, ids)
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
