// Package proc is a row of the process table, as ps prints it, and the
// reading of ps's text into rows. It runs nothing: gateway/process runs ps
// (Procs, StartTimesOf), and gateway/claude reads Claude Code's processes
// from the rows.
package proc

import (
	"errors"
	"strconv"
	"strings"
)

// Proc is a process from ps.
type Proc struct {
	PID, PPID int
	Stat      string
	Args      string
}

// Parse reads ps's "pid ppid stat args…" lines. A ps that lists no
// process failed too.
func Parse(out []byte) ([]Proc, error) {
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

// ParseStartTimes reads ps's "pid lstart" lines into each pid's start
// time, its spaces collapsed. A line without a start time is skipped.
func ParseStartTimes(out []byte) map[int]string {
	m := map[int]string{}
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
