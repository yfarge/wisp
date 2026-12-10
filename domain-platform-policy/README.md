# domain-platform-policy

The policy file and its checker.

Owns the policy file (today: deny lists keyed resource/action, each with the action in words and the reason it is refused; becomes Cerbos-shaped when conditions land) and the checker every domain calls before a change. A refusal is a `*check.Refusal` carrying its reasons.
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
