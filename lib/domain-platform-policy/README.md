# domain-platform-policy

The policy file and its checker.

Owns the policy file and the checker every domain calls before a change. The file is Cerbos-shaped and deny-only: each `resource/action` has a `what` and a list of `deny` rules. A rule has `roles` (user, agent), an optional `when` (the name of a condition) and a `reason`. Every rule that matches adds its reason; an action no rule matches is allowed.

The conditions are `outside_scope`, `not_sub_task` and `own_task_not_added_here`. They read the actor's scope and the `check.Facts` the caller passes about the target. A file that names an unknown condition or role fails to load.

A refusal is a `*check.Refusal` carrying its reasons.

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
