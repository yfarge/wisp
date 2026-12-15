package command

import (
	"path/filepath"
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
		client.AppLog(hookLogFile(), "deciding who is calling: "+err.Error(), "")
	}
	return a
}

// hookLogFile is hook.log, in logs/ in wisp's state folder. With no
// XDG_STATE_HOME and no home folder, the folder is relative, as the
// store's is.
func hookLogFile() string {
	p, err := client.DefaultPaths()
	if err != nil {
		p = client.PathsIn(filepath.Join(".local", "state", "wisp"))
	}
	return p.LogFile("hook.log")
}

// lastOutputLine is the last line of a wisp command's output, without
// its "wisp: ".
func lastOutputLine(s string) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimPrefix(ls[len(ls)-1], "wisp: ")
}
