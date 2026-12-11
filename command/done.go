package command

import (
	"fmt"
	"time"

	"wisp/lib/common/errs"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-task/task"
)

const doneUsage = `usage: wisp done [<task>] "<reason>" | wisp done [<task>] --clear`

// RunDone is `wisp done [<task>] "<reason>"` and `wisp done [<task>]
// --clear`: an agent proposes that its task be removed, with why. It only
// marks the task; the user removes it. With one argument it's the task
// you're in. An agent marks only its own task and its sub tasks. Clearing
// a task that isn't marked changes and records nothing.
func RunDone(args []string) error {
	args, clear := takeFlag(args, "--clear")
	var arg, reason string
	switch {
	case clear && len(args) <= 1:
		if len(args) == 1 {
			arg = args[0]
		}
	case !clear && len(args) == 1:
		reason = args[0]
	case !clear && len(args) == 2:
		arg, reason = args[0], args[1]
	default:
		return errs.UsageText(doneUsage)
	}
	reason = oneLineText(reason)
	if !clear && reason == "" {
		return errs.UsageText(doneUsage)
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
	if t.Worktree != nil {
		return errs.New(errs.Usage, "a task is marked whole; wisp done <task> \"<reason>\" marks it")
	}
	by := currentActor(st)
	if err := refuseAgent(by, "task", "done", policycheck.Facts{Task: string(t.Task.ID)}); err != nil {
		return err
	}
	if clear && t.Task.DoneReason == "" {
		fmt.Printf("wisp: %s wasn't marked ready to remove\n", t.Task.Name)
		return nil
	}

	kind := eventlog.DoneMarked
	var detail map[string]any
	if clear {
		kind = eventlog.DoneCleared
	} else {
		detail = map[string]any{"reason": reason}
	}
	// The mark and its event are one change.
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if err := task.SetDone(tx, t.Task.ID, reason, time.Time{}); err != nil {
		return err
	}
	if err := eventlog.Record(tx, eventlog.Event{Kind: kind, Task: t.Task.Name, TaskID: t.Task.ID.Qid(), Actor: by, Detail: detail}); err != nil {
		return errs.New(errs.Internal, "recording %s for %s: %w", kind, t.Task.Name, err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	if clear {
		fmt.Printf("wisp: %s is no longer marked ready to remove\n", t.Task.Name)
		return nil
	}
	fmt.Printf("wisp: %s is ready to remove: %s; the user removes it (x in the picker, or wisp remove %s)\n", t.Task.Name, reason, t.Task.Name)
	return nil
}
