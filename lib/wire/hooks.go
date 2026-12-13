package wire

// PathHooks takes a hook's envelope: POST /v1/hooks/{harness}.
const PathHooks = "/v1/hooks/"

// HeaderHeldTokens names the agent tokens a harness's env file holds, as
// agent id and secret hash pairs in the order of its lines, never the
// secrets: a SessionStart's answer says which of them no longer hold.
const HeaderHeldTokens = "Wisp-Held-Tokens"

// HookAnswer is wispd's answer to a posted hook: what the hook prints for
// its harness, and its verdict on the tokens the request named.
type HookAnswer struct {
	Stdout string       `json:"stdout,omitempty"`
	Tokens *HeldVerdict `json:"tokens,omitempty"` // nil when the hook judged none
}

// HeldVerdict names, by their place in HeaderHeldTokens, the tokens that
// don't hold for the pane's agent: the hook drops their lines.
type HeldVerdict struct {
	Dead []int `json:"dead"`
}
