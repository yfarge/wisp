package wire

const (
	// HeaderAIAgent is "1" when the caller's AI_AGENT is set: an agent
	// harness runs it. It only ever makes the caller an agent.
	HeaderAIAgent = "Wisp-AI-Agent"

	PathAgents   = "/v1/agents"     // POST AgentStart: AgentToken; the user starts an agent in a pane
	PathOwnAgent = "/v1/agents/own" // POST: AgentToken for the caller's own pane's open agent
)

// AgentStart asks wispd to start the agent of a pane, as `wisp agent`
// does before it runs the agent's command.
type AgentStart struct {
	Harness string `json:"harness"`           // "claude"
	Pane    string `json:"pane"`              // $TMUX_PANE, on the server Wisp-Tmux-Socket names
	Session string `json:"session,omitempty"` // the conversation, when resuming one
}

// AgentToken is an agent's id and a token for it: the agent's own secret,
// which only its hash is kept of.
type AgentToken struct {
	AgentID string `json:"agent_id"`
	Token   string `json:"token"`
}
