# domain-platform-policy

The policy file and its checker.

Owns the policy file and the checker every domain calls before a change. The file is Cerbos-shaped and deny-only: each `resource/action` has a `what` and a list of `deny` rules. A rule has `roles` (user, agent), an optional `when` (the name of a condition) and a `reason`. Every rule that matches adds its reason; an action no rule matches is allowed.

The conditions are `outside_scope`, `not_sub_task`, `own_task_not_added_here` and `not_its_run`. They read the actor's scope and the `check.Facts` the caller passes about the target. `not_its_run` holds unless the run was started by an agent of the actor's own task (`Facts.RunTask`). A file that names an unknown condition or role fails to load.

`check.Check(ctx, …)` checks the caller the context carries (`actor.With`). It fails closed: with no caller it returns `check.ErrNoCaller`, coded `internal`, even for an action the file doesn't list. `check.CheckActor` takes the actor itself; a command's early `refuseAgent` calls it.

Every domain service a workflow calls, each in its domain's `service.go`, and every workflow's `Steps` function, checks a key with `check.Check` first, with the caller from the context it is given: the engine puts the run's caller there before each activity, so a service checks the run's caller, never whoever runs the process. `session/stop` refuses an agent unless the task is one of its sub tasks (it stops every agent in the task). `task/create` isn't in the file: every caller with an actor may start a task. A service that serves both wisp migrate and wisp rename takes a `check.Why` (`check.Migrate` or `check.Rename`) and checks it with `check.CheckWhy`, which checks `task/migrate` or `task/rename` on the task; any other `why` is refused, coded `internal`, so a workflow can't pass a weaker key.

A refusal is a `*check.Refusal` carrying its reasons. `check.Refused` reports whether an error is the policy's own, a `*check.Refusal` or `check.ErrNoCaller`, wrapped or not, as for a best-effort step that warns of other errors but must still fail on a refusal.

It does not decide who is calling; agent's `caller` does.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  check --> policy
  policy
  end
```
