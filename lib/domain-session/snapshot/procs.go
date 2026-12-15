package snapshot

import (
	"time"

	"wisp/lib/common/proc"
)

// Parents maps each process's pid to its parent's.
func Parents(procs []proc.Proc) map[int]int {
	m := make(map[int]int, len(procs))
	for _, p := range procs {
		m[p.PID] = p.PPID
	}
	return m
}

// StartLayout is how ps prints lstart, with its spaces collapsed.
const StartLayout = "Mon Jan 2 15:04:05 2006"

// SameStart reports whether a recorded start time is now's, a UTC start
// time from process.StartTimesOf. Records from before start times were
// UTC hold local time, and match when they're the same moment.
func SameStart(recorded, now string) bool {
	if recorded == now {
		return true
	}
	t, err := time.ParseInLocation(StartLayout, now, time.UTC)
	return err == nil && t.In(time.Local).Format(StartLayout) == recorded
}
