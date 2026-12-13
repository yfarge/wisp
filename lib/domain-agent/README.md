# domain-agent

A line of work run by a harness in a pane.

Owns the agent's process, conversations, turns and token. There is one adapter per harness (`harness/claude` now): `harness.Adapter` names it and recognises its processes, and `harness.Adapters` lists them.
`agent` owns the `agent` table: each agent's id (`agent.ID`, a qid, with its display id beside it), harness, task, pane, resume command, cwd, owner pid and restore state, and when it started and ended. `agent.Start` decides, when a harness starts in a pane, whether the pane keeps its agent (`/clear`, compaction, restore, a resume of its own conversation) or a new one begins (a fresh start), and reopens an ended agent whose conversation is resumed. `agent.End` ends the pane's agent when its harness quits (Claude's `SessionEnd`, except for `/clear` and `/resume`, or the check finding Claude gone from a live pane); it keeps its resume record. `agent.StartIn` and `agent.EndIn` take the caller's transaction and the hook's time: the agent they start or end is stamped with it, and a start older than the pane's open agent, or than the end of its last one, changes nothing, so a late hook neither ends a newer agent nor makes one nothing will end. `agent` also decides on restore whether an agent resumes or starts fresh. `conversation` owns the `conversation` table: the transcript, recap, last exchange and name of each conversation an agent has; `NewIn`, `GetTitlesIn`, `TitleSetIn` and `TitleCheckedIn` take the caller's transaction. `turn` records an agent's turns as events, `turn.started` and `turn.ended` (`turn.Turn`: `agent_id`, `pane_id`, `session_id`, partitioned by the agent), and owns the `hook_inbox` table: the id of each hook envelope wispd has applied, its harness and when. `turn.Claim` puts an id in with what the envelope changed, so a posted copy and a spooled one apply once. `caller.HeldToken` carries a token an env file holds as its agent id and hash, never its secret (`caller.FormatHeld`, `caller.ParseHeld`). `caller` issues agent tokens, reads a `Wisp-Agent` header into a claim, and checks a claim against the hash `agent.SetTokenHash` stored (`agent.token_hash`, the sha256 of the secret in lowercase hex). `agent.ByID` reads an agent and its hash. `caller.Decide` decides who is calling from `caller.Evidence` (the caller's pid, readers for `ps` and tmux's panes, its token, whether `AI_AGENT` was set, and its pane hint with that pane's tmux socket) and `caller.Lookups` (the agent by id, a pane's open agent, a pane's id and task from its tags): a matching token names its agent; a token, `AI_AGENT`, or a harness a `harness.Adapter` recognises between the caller and its pane's first process make it an agent in that pane; anyone else is you. `CLAUDECODE` alone is not evidence. It reads `ps` and tmux only for a caller with no token, and adds no scope. A token whose agent has ended names no task: the caller is an agent with none. An agent `agent.Start` reopens holds no token, so the one it held before it ended stays dead; `agent.StartWithToken` starts an agent and stores its new token's hash in one transaction, and `agent.SetFirstTokenHash` gives an open agent a token only when it holds none. A pane hint counts only when the listed pane's socket is the hint's. `claude.ResumedSession` reads the conversation a `claude` command line resumes, which `wisp agent` sends wispd.
`agent/`, `conversation/` and `turn/` each hold `queries.sql` (every statement of the package, run through sqlc), `internal/db` (generated, never edited) and, in `agent/` and `conversation/`, `codec.go` (rows to values and back). The subquery that finds a pane's latest agent is written out in each query that needs it, and `domain-status` copies it; `TestEveryLatestAgentSubqueryIsTheSame` keeps every copy the same. Ids are typed: `agent.ID`, `pane.ID`, and a task's or session's qid. Callers still name an agent by its pane id: `agent.Current` is the pane's open agent. Restore and the resume record use the pane's last agent when none is open, so a stopped task's records are found.
It stores its task's id without interpreting it. It does not know tasks: `conversation.GetTitles` is given the task's outcome line. `agent.Get` and `agent.Start` (to find a conversation's last agent) read the conversation table, and `conversation.TranscriptsOf` the agent table: each joins two folders of this domain. The resume reads (`agent.GetResume`, `Recorded`, `SessionResumes`) join the `pane` table until stage 7: restore reads its own records.
What it offers the composer (`domain-orchestration/view`): `conversation.Latest`, which reads many agents' newest conversations at once by agent id, in the composer's transaction, ordered as `agent.Get` orders them (started_at, then rowid). The composer reads each pane's agent id from `domain-status`'s `Reporting`, so it reads no `pane` or `status` table through this domain.
`conversation.TranscriptsOf` lists the transcript files of a task's agents, which rename and migrate link to the new folder. When a session's folder moves (rename, migrate), `agent.MoveResumeDirs` moves its agents' resume folders in the caller's transaction. `agent.MoveResumeDirsIn` (`agent/service.go`) is the service a workflow calls for it, checking `task/migrate` or `task/rename` on the task, by the `why` it takes.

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
