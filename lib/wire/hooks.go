package wire

// PathHooks takes a hook's envelope: POST /v1/hooks/{harness}.
const PathHooks = "/v1/hooks/"

// HeaderHeldTokens names the agent tokens a harness's env file holds, as
// agent id and secret hash pairs in the order of its lines, never the
// secrets: a SessionStart's answer says which of them no longer hold.
const HeaderHeldTokens = "Wisp-Held-Tokens"

// HookAnswer is wispd's answer to a posted hook: what the hook prints for
// its harness, its verdict on the tokens the request named, and the error
// applying the hook met, which the poster reports: a Claude hook prints a
// status event's to stderr, wisp pane status and set-resume print theirs,
// and the router logs its own. An answer is a hook applied, whatever it
// holds.
type HookAnswer struct {
	Stdout string       `json:"stdout,omitempty"`
	Tokens *HeldVerdict `json:"tokens,omitempty"` // nil when the hook judged none
	Error  *Error       `json:"error,omitempty"`
}

// HeldVerdict names, by their place in HeaderHeldTokens, the tokens that
// don't hold for the pane's agent: the hook drops their lines.
type HeldVerdict struct {
	Dead []int `json:"dead"`
}

// HarnessWisp is the harness of wisp's own pane commands (wisp pane
// register, seen, status and set-resume), which tmux and agents run: their
// envelopes go to POST /v1/hooks/wisp, and are spooled as any hook's.
const HarnessWisp = "wisp"

// The events of HarnessWisp, one for each wisp pane command.
const (
	EventPaneRegister  = "pane-register"
	EventPaneSeen      = "pane-seen"
	EventPaneStatus    = "pane-status"
	EventPaneSetResume = "pane-set-resume"
)

// PaneHook is the payload of a wisp pane command's envelope: what its
// arguments said. The pane, the folder and the agent's process travel in
// the envelope itself.
type PaneHook struct {
	Status  string   `json:"status,omitempty"`  // pane-status: working, needs_you, done, idle, or "" for none
	Reason  string   `json:"reason,omitempty"`  // pane-status
	Agent   string   `json:"agent,omitempty"`   // pane-status: the harness reporting
	Command []string `json:"command,omitempty"` // pane-set-resume: the agent's resume command
	Clear   bool     `json:"clear,omitempty"`   // pane-set-resume --clear
}
