package wire

import (
	"fmt"
	"time"

	"wisp/lib/common/errs"
)

const (
	API    = 1 // bump on an incompatible change
	MinAPI = 1 // the oldest client API the daemon still serves

	HeaderBuild    = "Wisp-Build"
	HeaderAPI      = "Wisp-API"
	HeaderMinAPI   = "Wisp-Min-API"   // replies only
	HeaderClient   = "Wisp-Client"    // cli | hook | router | picker
	HeaderAgent    = "Wisp-Agent"     // the agent token, as WISP_AGENT holds it
	HeaderTmuxPane = "Wisp-Tmux-Pane" // $TMUX_PANE, sent only inside tmux
	// HeaderTmuxSocket is the socket of the caller's tmux server, the
	// first comma field of $TMUX: pane ids repeat across servers.
	HeaderTmuxSocket = "Wisp-Tmux-Socket"
	HeaderCwd        = "Wisp-Cwd" // the caller's working folder
	EnvAgent         = "WISP_AGENT"

	PathHealth  = "/v1/health"
	PathVersion = "/v1/version"
	PathTasks   = "/v1/tasks"   // GET: Tasks
	PathTask    = "/v1/tasks/"  // GET /v1/tasks/{ref}: TaskInfo; ref is what `wisp info` takes, url.PathEscape'd, "" for the caller's own
	PathRuns    = "/v1/runs"    // GET ?all=1: Runs
	PathRun     = "/v1/runs/"   // GET /v1/runs/{id}: Run; id is a qid or display id
	PathRestart = "/v1/restart" // POST: 202, then wispd exits 75

	ExitRestart = 75 // wispd wants launchd to start it again
)

// Health is the reply to PathHealth. It only ever gains fields: every build reads it.
type Health struct {
	OK bool `json:"ok"`
}

// Version is the reply to PathVersion. It only ever gains fields: every build reads it.
type Version struct {
	Build   string    `json:"build"`
	API     int       `json:"api"`
	MinAPI  int       `json:"min_api"`
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
	Exe     string    `json:"exe"`
}

const (
	CodeNotOwner    = "not_owner"
	CodeAPIMismatch = "api_mismatch"
	CodeNotFound    = string(errs.NotFound)
	CodeInternal    = string(errs.Internal)
)

// Error is the body of every failed reply.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Lines are what a command says before its error, each on its
	// stream: the config's warnings, which a refused start says first,
	// as the command did when it read config.toml itself, then what its
	// checks said before they refused.
	Lines []Line `json:"lines,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// Accepts reports whether a daemon serving [minAPI, api] takes a client at clientAPI.
func Accepts(minAPI, api, clientAPI int) bool {
	return clientAPI >= minAPI && clientAPI <= api
}
