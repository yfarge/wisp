// command/helpers.go
package command

import (
	"strings"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	agentcaller "wisp/lib/domain-agent/caller"
)

// takeFlag removes a boolean flag from args and reports whether it was there.
func takeFlag(args []string, flag string) ([]string, bool) {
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

// caller is who runs this command by kind alone (agentcaller.Local), with
// no task or scope: enough for a rule that always refuses, before wispd is
// reached. What failed while deciding it goes to hook.log; the kind is as
// decided without it.
func caller() actor.Actor {
	a, err := agentcaller.Local()
	hookLogErr("deciding who is calling", err)
	return a
}

// lastLine is the last line of a wisp command's output, without its
// "wisp: ".
func lastLine(s string) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimPrefix(ls[len(ls)-1], "wisp: ")
}

// hookLogErr writes err, after what, to hook.log, for work that has
// nobody to tell: deciding who is calling, or a setup run's end it can't
// record.
func hookLogErr(what string, err error) {
	if err != nil {
		client.AppLog(client.DefaultLogFile("hook.log"), what+": "+err.Error(), "")
	}
}
