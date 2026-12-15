package picker

import (
	"strings"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	agentcaller "wisp/lib/domain-agent/caller"
)

// The picker's own copies of small helpers the CLI has too (Decision 9):
// the picker, jump and tmux-init use nothing else of the CLI's.

// cutFlag removes a boolean flag from args and reports whether it was
// there.
func cutFlag(args []string, flag string) ([]string, bool) {
	var rest []string
	found := false
	for _, a := range args {
		if a == flag {
			found = true
		} else {
			rest = append(rest, a)
		}
	}
	return rest, found
}

// localCaller is who runs this command by kind alone (agentcaller.Local),
// with no task or scope: enough for a rule that always refuses, before
// wispd is reached. What failed while deciding it goes to hook.log; the
// kind is as decided without it.
func localCaller() actor.Actor {
	a, err := agentcaller.Local()
	if err != nil {
		client.AppLog(client.DefaultLogFile("hook.log"), "deciding who is calling: "+err.Error(), "")
	}
	return a
}

// lastOutputLine is the last line of a wisp command's output, without
// its "wisp: ".
func lastOutputLine(s string) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimPrefix(ls[len(ls)-1], "wisp: ")
}
