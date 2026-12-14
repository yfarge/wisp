package wire

import "encoding/json"

// PathRouter decides a tool call for the hook router (wisp _hook):
// POST /v1/router takes a RouterCall and answers a RouterAnswer.
const PathRouter = "/v1/router"

// RouterCall is a tool call the router asks wispd about. Input is the
// call's tool_name, tool_input and cwd, the fields wispd decides by, and
// the fields of RouterToolCall, which name the call for the calls in
// flight (Decision 37); never Claude's raw hook input. wispd neither logs
// it nor stores more of it than a RouterToolCall.
type RouterCall struct {
	Event string          `json:"event"` // PreToolUse | PostToolUse
	Cwd   string          `json:"cwd"`
	Input json.RawMessage `json:"input"`
}

// RouterRepo is one repo the call is about: its hooks for the event that
// take the call's tool, as settings.json has them (a JSON array, null for
// none); why its settings couldn't be read, which blocks the call; and on
// PreToolUse, what its permission rules decided, when they decided.
type RouterRepo struct {
	Name  string          `json:"name"`
	Dir   string          `json:"dir"`
	Hooks json.RawMessage `json:"hooks"`
	Error string          `json:"error,omitempty"`
	Rule  *RouterRule     `json:"rule,omitempty"`
}

// NewRouterRepo is a repo of wispd's answer, from what permissions.Route
// gave of it: its hooks, its settings' error, and its rules' decision and
// rule, a Rule only when they decided. wispd answers with it, and the
// router's tests build wispd's answer with it, so the two copy the same
// fields.
func NewRouterRepo(name, dir string, hooks json.RawMessage, settingsErr, decision, rule string) RouterRepo {
	r := RouterRepo{Name: name, Dir: dir, Hooks: hooks, Error: settingsErr}
	if decision != "" {
		r.Rule = &RouterRule{Decision: decision, Rule: rule}
	}
	return r
}

// RouterRule is what a repo's permission rules said of a call: deny, ask
// or allow, and the rule that said it ("permissions.deny: Bash(rm *)").
type RouterRule struct {
	Decision string `json:"decision"`
	Rule     string `json:"rule"`
}

// RouterAnswer is wispd's answer to the router: the call's task, by name,
// and each repo the call is about, in order. No repo: the call goes
// through. The router runs the hooks itself and combines their answers
// with the rules' (taskhook.Run).
type RouterAnswer struct {
	Task  string       `json:"task,omitempty"`
	Repos []RouterRepo `json:"repos"`
}

// HarnessRouter is the harness of the router's own envelopes, posted to
// POST /v1/hooks/router and spooled as any hook's: its blocks, its own
// failures, and a PreToolUse or PostToolUse wispd didn't answer (Event
// "PreToolUse", payload RouterToolCall; "PostToolUse", payload
// RouterPostToolUse).
const HarnessRouter = "router"

// The router's events besides PostToolUse.
const (
	EventRouterBlocked = "blocked" // payload RouterBlocked: wispd records hook_blocked
	EventRouterError   = "error"   // payload RouterFailed: wispd records router_error
)

// RouterBlocked is a call the router refused: which hooks or rules did,
// in which repos. Cwd is the call's folder, which names its task.
type RouterBlocked struct {
	Event  string        `json:"event"` // PreToolUse | PostToolUse
	Tool   string        `json:"tool"`
	Cwd    string        `json:"cwd"`
	Blocks []RouterBlock `json:"blocks"`
}

// RouterBlock is one refusal: the repo, the hook's command line or the
// rule, and what the call works on (its file, folder or command).
type RouterBlock struct {
	Repo   string `json:"repo"`
	Hook   string `json:"hook"`
	Target string `json:"target"`
}

// RouterFailed is the router's own failure, after which it let the call
// through. Cwd is the call's folder when the router read one.
type RouterFailed struct {
	Event string `json:"event"`
	Error string `json:"error"`
	Cwd   string `json:"cwd,omitempty"`
}

// RouterToolCall is what names a tool call for wispd's calls in flight,
// which tell a command you typed with ! from the agent's (Decision 37,
// 7b-5 F16): its conversation, its tool_use_id, the subagent that made it
// (Claude's agent_id, "" for the conversation's own), and of its
// tool_input only how long it may run (timeout, in milliseconds) and
// whether it runs in the background, each as Claude sent it. The router
// sends these fields in a RouterCall's Input, beside the rest, and a
// PreToolUse it spools when wispd misses it keeps only them: never the
// command.
type RouterToolCall struct {
	ToolName  string          `json:"tool_name"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
	AgentID   string          `json:"agent_id,omitempty"`
	Cwd       string          `json:"cwd,omitempty"`
	ToolInput RouterToolInput `json:"tool_input"`
}

// RouterToolInput is what a RouterToolCall keeps of the call's tool_input.
type RouterToolInput struct {
	Timeout    json.RawMessage `json:"timeout,omitempty"`
	Background json.RawMessage `json:"run_in_background,omitempty"`
}

// RouterPostToolUse is what a spooled PostToolUse keeps of the call: the
// fields that name it, never its input or result.
type RouterPostToolUse struct {
	ToolName  string `json:"tool_name"`
	ToolUseID string `json:"tool_use_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
}
