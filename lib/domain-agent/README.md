# domain-agent

A line of work run by a harness in a pane.

Owns the agent's process, conversations, turns and token. There is one adapter per harness (`harness/claude` now).
`agent` owns the `agent` table: each agent's id (`agent.ID`, a qid, with its display id beside it), harness, task, pane, resume command, cwd, owner pid and restore state, and when it started and ended. `agent.Start` decides, when a harness starts in a pane, whether the pane keeps its agent (`/clear`, compaction, restore, a resume of its own conversation) or a new one begins (a fresh start), and reopens an ended agent whose conversation is resumed. `agent.End` ends the pane's agent when its harness quits (Claude's `SessionEnd`, except for `/clear` and `/resume`, or the check finding Claude gone from a live pane); it keeps its resume record. `agent` also decides on restore whether an agent resumes or starts fresh. `conversation` owns the `conversation` table: the transcript, recap, last exchange and name of each conversation an agent has. `turn` turns harness events into facts about turns. `caller` tells an agent caller from you and issues and checks agent tokens.
`agent/` and `conversation/` each hold `queries.sql` (every statement of the package, run through sqlc), `internal/db` (generated, never edited) and `codec.go` (rows to values and back). The subquery that finds a pane's latest agent is written out in each query that needs it, and `domain-status` copies it; `TestEveryLatestAgentSubqueryIsTheSame` keeps every copy the same. Ids are typed: `agent.ID`, `pane.ID`, and a task's or session's qid. Callers still name an agent by its pane id: `agent.Current` is the pane's open agent. Restore and the resume record use the pane's last agent when none is open, so a stopped task's records are found.
It stores its task's id without interpreting it. It does not know tasks: `conversation.GetTitles` is given the task's outcome line. Until the composer exists (stage 5), `agent.Get` and `agent.List` read the conversation table, and `agent.List` the pane and its status (the `status` table, and `setup_run` to find a setup window's run), by joins.
`conversation.Latest` reads many agents' newest conversations at once, in the caller's transaction, ordered as `agent.Get` orders them (started_at, then rowid).
`conversation.TranscriptsOf` lists the transcript files of a task's agents, which rename and migrate link to the new folder. When a session's folder moves (rename, migrate), `agent.MoveResumeDirs` moves its agents' resume folders in the caller's transaction.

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
