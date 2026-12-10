package check

import (
	"errors"
	"testing"

	"wisp/lib/common/actor"
)

func TestAgentDeniedTodaysRules(t *testing.T) {
	for _, c := range []struct{ resource, action, what, reason string }{
		{"task", "archive", "archive a task", "it stops every agent in the task"},
		{"task", "migrate", "migrate tasks", "it moves every task's folders"},
		{"picker", "open", "use the picker", "the picker switches the user's terminal"},
		{"task", "rename", "rename a task", "it moves the task's folder, branches and session under its agents"},
		{"task", "resume", "resume a task", "resuming switches the user's terminal"},
		{"worktree", "force-remove", "force a remove", "it throws away unsaved work"},
		{"task", "remove", "remove a whole task, or its last worktree", "it deletes the task its agents work in"},
	} {
		t.Run(c.resource+"/"+c.action, func(t *testing.T) {
			err := Check(actor.Actor{Kind: actor.Agent}, c.resource, c.action)
			want := "agents can't " + c.what + ": " + c.reason + "; ask the user"
			if err == nil || err.Error() != want {
				t.Errorf("agent: got %v, want %q", err, want)
			}
			var r *Refusal
			if !errors.As(err, &r) || r.Resource != c.resource || r.Action != c.action ||
				len(r.Reasons) != 1 || r.Reasons[0] != c.reason {
				t.Errorf("agent: refusal %+v, want %s/%s with reason %q", r, c.resource, c.action, c.reason)
			}
			if err := Check(actor.Actor{Kind: actor.User}, c.resource, c.action); err != nil {
				t.Errorf("user: got %v, want nil", err)
			}
		})
	}
}

func TestUnknownActionAllowed(t *testing.T) {
	if err := Check(actor.Actor{Kind: actor.Agent}, "task", "no-such-action"); err != nil {
		t.Errorf("got %v, want nil", err)
	}
	if err := Check(actor.Actor{Kind: actor.Agent}, "nothing", "archive"); err != nil {
		t.Errorf("got %v, want nil", err)
	}
}
