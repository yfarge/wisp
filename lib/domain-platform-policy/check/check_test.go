package check

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-policy/policy"
)

const tableYAML = `
task/archive:
  what: archive a task
  deny:
    - roles: [agent]
      when: not_sub_task
      reason: it stops every agent in the task
task/migrate:
  what: migrate tasks
  deny:
    - roles: [agent]
      reason: it moves every task's folders
worktree/remove:
  what: remove that worktree
  deny:
    - roles: [agent]
      when: outside_scope
      reason: it's outside their task and its sub tasks
    - roles: [agent]
      when: own_task_not_added_here
      reason: their task's agents didn't add it
task/add-repo:
  what: add a repo to that task
  deny:
    - roles: [agent]
      when: outside_scope
      reason: it's outside their task and its sub tasks
task/setup:
  what: rerun that task's setup
  deny:
    - roles: [agent]
      when: outside_scope
      reason: it's outside their task and its sub tasks
task/set-about:
  what: set another task's outcome line
  deny:
    - roles: [agent]
      when: outside_scope
      reason: it belongs to that task's agents
worktree/force-remove:
  what: force a remove
  deny:
    - roles: [agent]
      reason: it throws away unsaved work
task/remove:
  what: remove a whole task, or its last worktree
  deny:
    - roles: [agent]
      when: not_sub_task
      reason: it deletes the task its agents work in
session/stop:
  what: stop that task's session
  deny:
    - roles: [agent]
      when: not_sub_task
      reason: it stops every agent in the task
workflow/resume:
  what: resume that run
  deny:
    - roles: [agent]
      when: not_its_run
      reason: another caller started it
workflow/cancel:
  what: cancel that run
  deny:
    - roles: [agent]
      when: not_its_run
      reason: another caller started it
workflow/abandon:
  what: abandon a run
  deny:
    - roles: [agent]
      reason: it leaves the work half done
workflow/run:
  what: run a workflow by its id
  deny:
    - roles: [agent]
      reason: only wisp starts it, once it has checked the run
`

// mustPolicy parses a policy file and checks its conditions, as the
// embedded file is, so no unchecked policy reaches checkWith.
func mustPolicy(t *testing.T, y string) policy.Policy {
	t.Helper()
	p, err := policy.Parse([]byte(y))
	if err == nil {
		err = validate(p)
	}
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// parentAgent is P's agent. C is P's sub task, and GC is C's.
var (
	parentAgent = actor.Actor{Kind: actor.Agent, TaskID: "P", Scope: actor.Scope{
		Tasks: []string{"P", "C", "GC"}, Worktrees: []string{"wP", "wP2", "wC", "wGC"}}}
	user = actor.Actor{Kind: actor.User}
)

func TestCheckFollowsTheScopeTable(t *testing.T) {
	p := mustPolicy(t, tableYAML)
	for _, c := range []struct {
		key  string
		f    Facts
		want string // the agent's refusal; "" for nil
	}{
		{"task/archive", Facts{Task: "C"}, ""},
		{"task/archive", Facts{Task: "GC"}, ""},
		{"task/archive", Facts{Task: "P"}, "agents can't archive a task: it stops every agent in the task; ask the user"},
		{"task/archive", Facts{Task: "U"}, "agents can't archive a task: it stops every agent in the task; ask the user"},
		{"worktree/remove", Facts{Task: "P", Worktree: "wP", AddedByTask: "P"}, ""},
		{"worktree/remove", Facts{Task: "P", Worktree: "wP2"}, "agents can't remove that worktree: their task's agents didn't add it; ask the user"},
		{"worktree/remove", Facts{Task: "C", Worktree: "wC"}, ""},
		{"worktree/remove", Facts{Task: "GC", Worktree: "wGC"}, ""},
		{"worktree/remove", Facts{Task: "U", Worktree: "wU"}, "agents can't remove that worktree: it's outside their task and its sub tasks; ask the user"},
		{"task/add-repo", Facts{Task: "P"}, ""},
		{"task/add-repo", Facts{Task: "C"}, ""},
		{"task/add-repo", Facts{Task: "GC"}, ""},
		{"task/add-repo", Facts{Task: "U"}, "agents can't add a repo to that task: it's outside their task and its sub tasks; ask the user"},
		{"task/setup", Facts{Task: "C"}, ""},
		{"task/setup", Facts{Task: "GC"}, ""},
		{"task/setup", Facts{Task: "U"}, "agents can't rerun that task's setup: it's outside their task and its sub tasks; ask the user"},
		{"task/set-about", Facts{Task: "P"}, ""},
		{"task/set-about", Facts{Task: "C"}, ""},
		{"task/set-about", Facts{Task: "GC"}, ""},
		{"task/set-about", Facts{Task: "U"}, "agents can't set another task's outcome line: it belongs to that task's agents; ask the user"},
		{"task/migrate", Facts{}, "agents can't migrate tasks: it moves every task's folders; ask the user"},
		// The keys the workflows' services and runs check (Decision 15).
		{"task/remove", Facts{Task: "P"}, "agents can't remove a whole task, or its last worktree: it deletes the task its agents work in; ask the user"},
		{"task/remove", Facts{Task: "C"}, ""},
		{"task/remove", Facts{Task: "GC"}, ""},
		{"task/remove", Facts{Task: "U"}, "agents can't remove a whole task, or its last worktree: it deletes the task its agents work in; ask the user"},
		{"worktree/force-remove", Facts{}, "agents can't force a remove: it throws away unsaved work; ask the user"},
		{"worktree/force-remove", Facts{Task: "C", Worktree: "wC"}, "agents can't force a remove: it throws away unsaved work; ask the user"},
		{"session/stop", Facts{Task: "P"}, "agents can't stop that task's session: it stops every agent in the task; ask the user"},
		{"session/stop", Facts{Task: "C"}, ""},
		{"session/stop", Facts{Task: "GC"}, ""},
		{"session/stop", Facts{Task: "U"}, "agents can't stop that task's session: it stops every agent in the task; ask the user"},
		{"workflow/resume", Facts{RunTask: "P"}, ""},
		{"workflow/resume", Facts{RunTask: "C"}, "agents can't resume that run: another caller started it; ask the user"},
		{"workflow/resume", Facts{}, "agents can't resume that run: another caller started it; ask the user"},
		{"workflow/cancel", Facts{RunTask: "P"}, ""},
		{"workflow/cancel", Facts{RunTask: "U"}, "agents can't cancel that run: another caller started it; ask the user"},
		{"workflow/abandon", Facts{RunTask: "P"}, "agents can't abandon a run: it leaves the work half done; ask the user"},
		{"workflow/run", Facts{RunTask: "P"}, "agents can't run a workflow by its id: only wisp starts it, once it has checked the run; ask the user"},
	} {
		res, act, _ := strings.Cut(c.key, "/")
		check := func(name string, err error, want string) {
			if want == "" && err != nil || want != "" && (err == nil || err.Error() != want) {
				t.Errorf("%s %s %+v: got %v, want %q", name, c.key, c.f, err, want)
			}
		}
		check("agent", checkWith(p, parentAgent, res, act, c.f), c.want)
		check("user", checkWith(p, user, res, act, c.f), "")
		check("embedded agent", CheckActor(parentAgent, res, act, c.f), c.want)
		check("embedded user", CheckActor(user, res, act, c.f), "")
	}
}

func TestEveryMatchingRuleAddsItsReason(t *testing.T) {
	p := mustPolicy(t, tableYAML)
	// No scope, acting on its own task: both rules of worktree/remove match.
	err := checkWith(p, actor.Actor{Kind: actor.Agent, TaskID: "P"}, "worktree", "remove", Facts{Task: "P"})
	want := "agents can't remove that worktree: it's outside their task and its sub tasks, and their task's agents didn't add it; ask the user"
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
	var r *Refusal
	if !errors.As(err, &r) || len(r.Reasons) != 2 {
		t.Errorf("got %+v, want two reasons", r)
	}
}

func TestAnAgentWithNoTaskIsRefusedEveryScopedAction(t *testing.T) {
	a := actor.Actor{Kind: actor.Agent}
	embedded, err := policy.Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]policy.Policy{"embedded": embedded, "table": mustPolicy(t, tableYAML)} {
		scoped := 0
		for key, e := range p {
			res, act, _ := strings.Cut(key, "/")
			for _, r := range e.Deny {
				if r.When == "" {
					continue
				}
				scoped++
				for _, f := range []Facts{{}, {Task: "T"}, {Worktree: "w"}, {Task: "T", Worktree: "w", AddedByTask: "T"}} {
					if err := checkWith(p, a, res, act, f); err == nil {
						t.Errorf("%s: %s %+v: got nil, want a refusal", name, key, f)
					}
				}
			}
		}
		if scoped == 0 {
			t.Fatalf("%s: no rule has a when", name)
		}
	}
}

func TestEveryConditionInThePolicyExists(t *testing.T) {
	p, err := policy.Load()
	if err != nil {
		t.Fatal(err)
	}
	known := Conditions()
	for key, e := range p {
		for _, r := range e.Deny {
			if r.When != "" && !slices.Contains(known, r.When) {
				t.Errorf("%s: when %q is not in Conditions() %v", key, r.When, known)
			}
		}
	}
	if len(known) != 4 {
		t.Errorf("Conditions() = %v, want 4", known)
	}
}

func TestAnUnknownConditionFailsTheLoad(t *testing.T) {
	p, err := policy.Parse([]byte("task/archive:\n  what: x\n  deny:\n    - roles: [agent]\n      when: no_such_condition\n      reason: y\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = validate(p)
	if err == nil || !strings.Contains(err.Error(), `task/archive: deny 1: unknown condition "no_such_condition"`) {
		t.Errorf("got %v, want an unknown condition error", err)
	}
}

// With more than one bad rule, the error names the first by key, every time.
func TestValidateNamesTheFirstBadRuleByKey(t *testing.T) {
	var y strings.Builder
	for _, key := range []string{"z/z", "m/m", "a/a", "q/q"} {
		y.WriteString(key + ":\n  what: x\n  deny:\n    - roles: [agent]\n      when: no_such_condition\n      reason: y\n")
	}
	p, err := policy.Parse([]byte(y.String()))
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if err := validate(p); err == nil || !strings.Contains(err.Error(), "policy file: a/a: ") {
			t.Fatalf("got %v, want the error to name a/a", err)
		}
	}
}

func TestUnknownActionAllowed(t *testing.T) {
	if err := CheckActor(actor.Actor{Kind: actor.Agent}, "task", "no-such-action", Facts{}); err != nil {
		t.Errorf("got %v, want nil", err)
	}
	if err := CheckActor(actor.Actor{Kind: actor.Agent}, "nothing", "archive", Facts{}); err != nil {
		t.Errorf("got %v, want nil", err)
	}
}

func TestAgentDeniedTodaysRules(t *testing.T) {
	for _, c := range []struct{ resource, action, what, reason string }{
		{"task", "archive", "archive a task", "it stops every agent in the task"},
		{"task", "migrate", "migrate tasks", "it moves every task's folders"},
		{"picker", "open", "use the picker", "the picker switches the user's terminal"},
		{"task", "rename", "rename a task", "it moves the task's folder, branches and session under its agents"},
		{"task", "resume", "resume a task", "it restarts every agent in the task"},
		{"worktree", "force-remove", "force a remove", "it throws away unsaved work"},
		{"task", "remove", "remove a whole task, or its last worktree", "it deletes the task its agents work in"},
		{"database", "restore", "restore the database", "it replaces every task's records"},
		{"database", "import", "import the old records", "it adds records for the user's old worktrees"},
		{"hooks", "install", "install or remove wisp's hooks", "it changes the user's Claude Code settings"},
		{"pane", "jump", "jump to the agent waiting longest", "it switches the user's terminal"},
		{"session", "stop", "stop that task's session", "it stops every agent in the task"},
	} {
		t.Run(c.resource+"/"+c.action, func(t *testing.T) {
			err := CheckActor(actor.Actor{Kind: actor.Agent}, c.resource, c.action, Facts{})
			want := "agents can't " + c.what + ": " + c.reason + "; ask the user"
			if err == nil || err.Error() != want {
				t.Errorf("agent: got %v, want %q", err, want)
			}
			var r *Refusal
			if !errors.As(err, &r) || r.Resource != c.resource || r.Action != c.action ||
				len(r.Reasons) != 1 || r.Reasons[0] != c.reason {
				t.Errorf("agent: refusal %+v, want %s/%s with reason %q", r, c.resource, c.action, c.reason)
			}
			if err := CheckActor(actor.Actor{Kind: actor.User}, c.resource, c.action, Facts{}); err != nil {
				t.Errorf("user: got %v, want nil", err)
			}
		})
	}
}

func TestARefusalIsRefusedForAgent(t *testing.T) {
	err := CheckActor(parentAgent, "task", "migrate", Facts{})
	if got := errs.CodeOf(err); got != errs.RefusedForAgent {
		t.Errorf("CodeOf = %q, want refused_for_agent", got)
	}
	if want := "agents can't migrate tasks: it moves every task's folders; ask the user"; err.Error() != want {
		t.Errorf("text = %q, want %q", err.Error(), want)
	}
}

// Refused tells the policy's errors, wrapped or not, from any other.
func TestRefused(t *testing.T) {
	refusal := CheckActor(parentAgent, "task", "migrate", Facts{})
	for _, err := range []error{refusal, ErrNoCaller, fmt.Errorf("moving: %w", refusal), fmt.Errorf("moving: %w", ErrNoCaller)} {
		if !Refused(err) {
			t.Errorf("Refused(%v) = false, want true", err)
		}
	}
	for _, err := range []error{nil, errors.New("tmux: no server"), errs.New(errs.RefusedForAgent, "not the policy's")} {
		if Refused(err) {
			t.Errorf("Refused(%v) = true, want false", err)
		}
	}
}

// With no caller in the context Check refuses before it looks the key up,
// so a key the file doesn't list (task/create) is refused too.
func TestCheckFailsClosed(t *testing.T) {
	for _, key := range []string{"task/archive", "task/create"} {
		res, act, _ := strings.Cut(key, "/")
		err := Check(context.Background(), res, act, Facts{Task: "C"})
		if !errors.Is(err, ErrNoCaller) {
			t.Errorf("%s with no caller: got %v, want ErrNoCaller", key, err)
		}
		if got := errs.CodeOf(err); got != errs.Internal {
			t.Errorf("%s with no caller: code %q, want internal", key, got)
		}
		if err := Check(actor.With(context.Background(), user), res, act, Facts{Task: "U"}); err != nil {
			t.Errorf("%s as the user: got %v, want nil", key, err)
		}
	}
	if want := "no caller in the context; refused"; ErrNoCaller.Error() != want {
		t.Errorf("ErrNoCaller = %q, want %q", ErrNoCaller.Error(), want)
	}
	ctx := actor.With(context.Background(), parentAgent)
	var r *Refusal
	if err := Check(ctx, "task", "archive", Facts{Task: "U"}); !errors.As(err, &r) {
		t.Errorf("an agent outside its scope: got %v, want a *Refusal", err)
	}
	if err := Check(ctx, "task", "archive", Facts{Task: "C"}); err != nil {
		t.Errorf("an agent on its sub task: got %v, want nil", err)
	}
	if err := Check(ctx, "task", "create", Facts{}); err != nil {
		t.Errorf("an agent on an unlisted key: got %v, want nil", err)
	}
}

func TestNotItsRun(t *testing.T) {
	for _, c := range []struct {
		action, what string
	}{{"resume", "resume that run"}, {"cancel", "cancel that run"}} {
		for _, f := range []struct {
			runTask string
			refused bool
		}{{"P", false}, {"", true}, {"Q", true}} {
			err := CheckActor(parentAgent, "workflow", c.action, Facts{RunTask: f.runTask})
			want := ""
			if f.refused {
				want = "agents can't " + c.what + ": another caller started it; ask the user"
			}
			if want == "" && err != nil || want != "" && (err == nil || err.Error() != want) {
				t.Errorf("agent of P, workflow/%s of a run by %q: got %v, want %q", c.action, f.runTask, err, want)
			}
			if err := CheckActor(user, "workflow", c.action, Facts{RunTask: f.runTask}); err != nil {
				t.Errorf("user, workflow/%s of a run by %q: got %v, want nil", c.action, f.runTask, err)
			}
		}
	}
}

func TestWorkflowAbandonAndRunRefuseEveryAgent(t *testing.T) {
	for _, c := range []struct{ action, what, reason string }{
		{"abandon", "abandon a run", "it leaves the work half done"},
		{"run", "run a workflow by its id", "only wisp starts it, once it has checked the run"},
	} {
		want := "agents can't " + c.what + ": " + c.reason + "; ask the user"
		for _, f := range []Facts{{}, {RunTask: "P"}, {Task: "P", RunTask: "P"}} {
			if err := CheckActor(parentAgent, "workflow", c.action, f); err == nil || err.Error() != want {
				t.Errorf("agent, workflow/%s %+v: got %v, want %q", c.action, f, err, want)
			}
			if err := CheckActor(user, "workflow", c.action, f); err != nil {
				t.Errorf("user, workflow/%s %+v: got %v, want nil", c.action, f, err)
			}
		}
	}
}

// A service that serves both rename and migrate checks the action its
// why names, on the task: task/migrate refuses every agent, task/rename
// one outside its sub tasks. Any other why is wisp's bug, and refused.
func TestCheckWhy(t *testing.T) {
	agent := actor.With(context.Background(), parentAgent)
	asUser := actor.With(context.Background(), user)
	for _, c := range []struct {
		why  Why
		task string
		want string
	}{
		{Migrate, "C", "agents can't migrate tasks: it moves every task's folders; ask the user"},
		{Rename, "C", ""},
		{Rename, "U", "agents can't rename a task: it moves the task's folder, branches and session under its agents; ask the user"},
	} {
		err := CheckWhy(agent, c.why, c.task)
		if c.want == "" && err != nil || c.want != "" && (err == nil || err.Error() != c.want) {
			t.Errorf("agent of P, %s of %s: got %v, want %q", c.why, c.task, err, c.want)
		}
		if err := CheckWhy(asUser, c.why, c.task); err != nil {
			t.Errorf("user, %s of %s: got %v, want nil", c.why, c.task, err)
		}
		if err := CheckWhy(context.Background(), c.why, c.task); !errors.Is(err, ErrNoCaller) {
			t.Errorf("no caller, %s of %s: got %v, want ErrNoCaller", c.why, c.task, err)
		}
	}
	for _, why := range []Why{"", "archive", "remove"} {
		if err := CheckWhy(asUser, why, "C"); errs.CodeOf(err) != errs.Internal {
			t.Errorf("user, why %q: got %v, want an internal error", why, err)
		}
	}
}
