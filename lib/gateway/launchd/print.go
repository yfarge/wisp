package launchd

import (
	"bufio"
	"bytes"
	"strconv"
	"strings"
)

// State is what launchctl print says about the agent.
type State struct {
	Loaded, Running bool
	PID             int
	Program         string
	LastExit        string
}

// ParsePrint reads the output of launchctl print for a loaded agent. It takes
// the first line for each key, which is the job's own; nested sections repeat
// some keys. Loaded is always true: a job that isn't loaded prints nothing.
func ParsePrint(out []byte) State {
	s := State{Loaded: true}
	var seenState, seenPID, seenProgram, seenExit bool
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), " = ")
		if !ok {
			continue
		}
		switch k {
		case "state":
			if !seenState {
				seenState, s.Running = true, v == "running"
			}
		case "pid":
			if !seenPID {
				seenPID = true
				s.PID, _ = strconv.Atoi(v)
			}
		case "program":
			if !seenProgram {
				seenProgram, s.Program = true, v
			}
		case "last exit code":
			if !seenExit {
				seenExit, s.LastExit = true, v
			}
		}
	}
	return s
}
