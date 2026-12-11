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
	HeaderMinAPI   = "Wisp-Min-API" // replies only
	HeaderClient   = "Wisp-Client"  // cli | hook | router | picker
	HeaderAgent    = "Wisp-Agent"   // the agent token, as WISP_AGENT holds it
	HeaderTmuxPane = "Wisp-Tmux-Pane"
	EnvAgent       = "WISP_AGENT"

	PathHealth  = "/v1/health"
	PathVersion = "/v1/version"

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
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// Accepts reports whether a daemon serving [minAPI, api] takes a client at clientAPI.
func Accepts(minAPI, api, clientAPI int) bool {
	return clientAPI >= minAPI && clientAPI <= api
}
