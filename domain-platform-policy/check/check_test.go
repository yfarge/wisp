package check

import (
	"testing"

	"wisp/common/actor"
)

func TestAgentDeniedTodaysRules(t *testing.T) {
	for _, c := range []struct{ resource, action, what string }{
		{"task", "archive", "archive a task"},
		{"task", "migrate", "migrate tasks"},
		{"picker", "open", "use the picker"},
		{"task", "rename", "rename a task"},
		{"task", "resume", "resume a task"},
		{"worktree", "force-remove", "force a remove"},
		{"task", "remove", "remove a whole task, or its last worktree"},
	} {
		t.Run(c.resource+"/"+c.action, func(t *testing.T) {
			err := Check(actor.Actor{Kind: actor.Agent}, c.resource, c.action)
			want := "agents can't " + c.what + "; ask the user"
			if err == nil || err.Error() != want {
				t.Errorf("agent: got %v, want %q", err, want)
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
