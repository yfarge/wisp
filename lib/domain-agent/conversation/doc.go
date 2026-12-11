// Package conversation owns the conversation table: what wisp keeps of each conversation an agent has, keyed by the agent and the harness's session id. That is the transcript read at the end of a turn (recap, last prompt and reply), the conversation's name and the ask to set it. Callers name it by its pane: writes go to the conversation the pane's open agent is in, created on its first write. New records the agent entering another conversation.
//
// Latest reads many agents' newest conversations in one query, in the caller's transaction: started_at, then rowid, as agent.Get orders them. An agent with none has no entry.
package conversation
