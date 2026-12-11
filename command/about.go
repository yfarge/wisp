package command

import (
	"fmt"
	"strings"

	"wisp/lib/common/errs"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

const aboutUsage = `usage: wisp about [<task>] "<outcome>" | wisp about [<task>] --clear`

// RunAbout is `wisp about [<task>] "<outcome>"` and `wisp about [<task>]
// --clear`: a task's one-line outcome, shown in the picker, wisp list and
// wisp info. With one argument it's the outcome of the task you're in. An
// agent sets only its own task's and its sub tasks'.
func RunAbout(args []string) error {
	args, clear := takeFlag(args, "--clear")
	var arg, text string
	switch {
	case clear && len(args) <= 1:
		if len(args) == 1 {
			arg = args[0]
		}
	case !clear && len(args) == 1:
		text = args[0]
	case !clear && len(args) == 2:
		arg, text = args[0], args[1]
	default:
		return errs.UsageText(aboutUsage)
	}
	text = oneLineText(text)
	if !clear && text == "" {
		return errs.UsageText(aboutUsage)
	}

	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	t, err := lookupChange(st, cfg, arg)
	if err != nil {
		return err
	}
	if err := refuseAgent(currentActor(st), "task", "set-about", policycheck.Facts{Task: string(t.Task.ID)}); err != nil {
		return err
	}
	if err := setAbout(st, t.Task, text); err != nil {
		return err
	}
	if text == "" {
		fmt.Printf("wisp: %s has no outcome line now\n", t.Task.Name)
	} else {
		fmt.Printf("wisp: %s: %s\n", t.Task.Name, text)
	}
	return nil
}

// setAbout sets a task's outcome line, empty to clear, and records it.
func setAbout(st *sqlite.Store, t *task.Task, text string) error {
	if err := task.SetAbout(st, t.ID, text); err != nil {
		return err
	}
	recordEvent(st, currentActor(st), eventlog.Event{Kind: eventlog.AboutSet, Task: t.Name, TaskID: t.ID.Qid(),
		Detail: map[string]any{"about": text}})
	return nil
}

// oneLineText is s on one line: it's a line, so newlines and runs of
// spaces become one space.
func oneLineText(s string) string { return strings.Join(strings.Fields(s), " ") }
