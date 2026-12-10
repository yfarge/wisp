# domain-platform-policy

The policy file and its checker.

Owns the policy file (Cerbos-shaped: resource, action, effect, role, condition) and the checker every domain calls before a change.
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
