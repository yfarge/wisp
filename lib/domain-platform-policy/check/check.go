// Package check is the checker every caller asks before a change.
package check

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-policy/policy"
)

var rules = mustLoad()

func mustLoad() policy.Policy {
	p, err := policy.Load()
	if err == nil {
		err = validate(p)
	}
	if err != nil {
		panic(err) // the embedded file is checked by tests
	}
	return p
}

// Facts are what the caller knows about the target of the action; the
// conditions in the policy file read them.
type Facts struct {
	Task        string // the target task's qid
	Worktree    string // the target worktree's qid
	AddedByTask string // the task whose agent added the worktree; "" when the user did, or not known
	RunTask     string // the task id of the agent that started a run; "" for the user
}

// conditions are the names a rule's `when` may use.
var conditions = map[string]func(a actor.Actor, f Facts) bool{
	// The target is outside the actor's task and its sub tasks. With no
	// target named, it is outside.
	"outside_scope": func(a actor.Actor, f Facts) bool {
		switch {
		case f.Task != "":
			return !a.Scope.HasTask(f.Task)
		case f.Worktree != "":
			return !a.Scope.HasWorktree(f.Worktree)
		}
		return true
	},
	// The target isn't a sub task of the actor's task: it names no task,
	// is the actor's own task, or is outside its scope.
	"not_sub_task": func(a actor.Actor, f Facts) bool {
		return f.Task == "" || f.Task == a.TaskID || !a.Scope.HasTask(f.Task)
	},
	// The target is the actor's own task, and its agents didn't add the worktree.
	"own_task_not_added_here": func(a actor.Actor, f Facts) bool {
		return f.Task != "" && f.Task == a.TaskID && f.AddedByTask != a.TaskID
	},
	// The run wasn't started by an agent of the actor's task: the user
	// started it, or another task's agent did.
	"not_its_run": func(a actor.Actor, f Facts) bool {
		return f.RunTask == "" || f.RunTask != a.TaskID
	},
}

// Conditions lists the condition names a policy file may use, sorted.
func Conditions() []string {
	names := make([]string, 0, len(conditions))
	for n := range conditions {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// validate fails on a rule that names a condition this package doesn't
// have. It reads the keys in order, so the error names the same rule each
// time.
func validate(p policy.Policy) error {
	keys := make([]string, 0, len(p))
	for key := range p {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		for i, r := range p[key].Deny {
			if _, ok := conditions[r.When]; r.When != "" && !ok {
				return fmt.Errorf("policy file: %s: deny %d: unknown condition %q (known: %s)", key, i+1, r.When, strings.Join(Conditions(), ", "))
			}
		}
	}
	return nil
}

// Refusal is the error Check and CheckActor return: who was refused, what,
// and the reasons. Reasons is a list because more than one rule can refuse
// the same action.
type Refusal struct {
	Kind     string // the actor kind refused, such as "agent"
	Resource string
	Action   string
	What     string // the action in words, such as "archive a task"
	Reasons  []string
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("%ss can't %s: %s; ask the user", r.Kind, r.What, strings.Join(r.Reasons, ", and "))
}

// ErrCode marks a refusal as one for an agent.
func (r *Refusal) ErrCode() errs.Code { return errs.RefusedForAgent }

// ErrNoCaller is Check's error for a context with no actor in it. It is a
// bug in wisp, never the user's mistake, so its code is internal.
var ErrNoCaller error = errs.New(errs.Internal, "no caller in the context; refused")

// Refused reports whether err is the policy's, wrapped or not: a
// Refusal, or ErrNoCaller. A best-effort step returns such an error and
// prints any other as a warning.
func Refused(err error) bool {
	var r *Refusal
	return errors.As(err, &r) || errors.Is(err, ErrNoCaller)
}

// Check is CheckActor with the actor ctx carries (actor.With). It fails
// closed: with no actor it returns ErrNoCaller, even for a resource and
// action the policy doesn't list.
func Check(ctx context.Context, resource, action string, f Facts) error {
	a, ok := actor.From(ctx)
	if !ok {
		return ErrNoCaller
	}
	return CheckActor(a, resource, action, f)
}

// Why is why a task's folder and records move: the action, on a task,
// that a service serving both wisp rename and wisp migrate checks.
type Why string

const (
	Migrate Why = "migrate" // task/migrate, which refuses every agent
	Rename  Why = "rename"  // task/rename, which refuses an agent outside its sub tasks
)

// CheckWhy is Check of task/<why> on the task task. A why other than
// Migrate and Rename is wisp's bug: refused, coded internal, so a
// workflow can't pass a weaker key.
func CheckWhy(ctx context.Context, why Why, task string) error {
	if why != Migrate && why != Rename {
		return errs.New(errs.Internal, "no such reason to move a task: %q", why)
	}
	return Check(ctx, "task", string(why), Facts{Task: task})
}

// CheckActor returns nil when a may do action on resource, else a *Refusal
// with the reason of every rule that matches. A resource and action the
// policy doesn't list are allowed.
func CheckActor(a actor.Actor, resource, action string, f Facts) error {
	return checkWith(rules, a, resource, action, f)
}

func checkWith(p policy.Policy, a actor.Actor, resource, action string, f Facts) error {
	e, ok := p[resource+"/"+action]
	if !ok {
		return nil
	}
	var reasons []string
	for _, r := range e.Deny {
		if slices.Contains(r.Roles, a.Kind) && (r.When == "" || conditions[r.When](a, f)) {
			reasons = append(reasons, r.Reason)
		}
	}
	if len(reasons) == 0 {
		return nil
	}
	return &Refusal{Kind: a.Kind, Resource: resource, Action: action, What: e.What, Reasons: reasons}
}
