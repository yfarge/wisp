# domain-agent

A line of work run by a harness in a pane.

Owns the agent's process, conversations, turns and token. There is one adapter per harness (`harness/claude` now).
`agent` holds the agent's conversation id and transcript, its resume command, cwd, owner pid and restore state, and decides on restore whether an agent resumes or starts fresh. `conversation` holds the transcript, recap, last exchange and name of the conversation an agent is in. `turn` turns harness events into facts about turns. `caller` tells an agent caller from you and issues and checks agent tokens.
It stores its task's id without interpreting it. It does not know tasks. Until the schema split, `conversation.GetTitles` reads the task's outcome line by a join.
When a session's folder moves (rename, migrate), `agent.MoveResumeDirs` moves its agents' resume folders in the caller's transaction.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  agent --> harness
  caller --> agent
  caller --> harness
  config
  conversation --> agent
  conversation --> harness
  harness
  turn --> agent
  turn --> harness
  end
```
