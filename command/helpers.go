// command/helpers.go
package command

import (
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
	logErr("deciding who is calling", err)
	return a
}
