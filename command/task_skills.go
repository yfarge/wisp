package command

import (
	"context"
	"fmt"
	"os"

	"wisp/lib/client"
)

// linkEveryTaskSkills has r's wispd link every task's skills (POST
// /v1/skills/link), so tasks made before wisp linked skills get theirs,
// and says which tasks' links changed: each task's warnings on stderr,
// then its "linked" line. install-hooks calls it once installDaemon has
// wispd of this build answering; a call that fails is a warning. It
// waits as long as a command that does work (StartBudget): linking had
// no time limit.
func linkEveryTaskSkills(ctx context.Context, r client.Reach) {
	c, err := r.Daemon(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: not linking the tasks' skills: %v\n", err)
		return
	}
	got, err := c.LinkSkills(ctx, client.StartBudget)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: not linking the tasks' skills: %v\n", client.FromWire(err))
		return
	}
	for _, t := range got.Tasks {
		for _, line := range t.Warnings {
			fmt.Fprintln(os.Stderr, line)
		}
		if t.Changed {
			fmt.Printf("wisp: linked %d %s in %s\n", t.Linked, plural(t.Linked, "skill", "skills"), t.Name)
		}
	}
}
