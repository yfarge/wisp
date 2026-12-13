package wire

import "time"

// PathDoctor is GET /v1/doctor: Doctor, what wispd knows about itself and
// its runs.
const PathDoctor = "/v1/doctor"

// Doctor is the reply to PathDoctor, and what `wisp doctor` reports from.
// Parked and Interrupted are the runs in those states, and Consumers the
// event consumers that are failing. Each is always a list, empty when
// there are none.
type Doctor struct {
	Version     Version    `json:"version"`
	Schema      int        `json:"schema"` // the database schema wispd runs
	Parked      []Run      `json:"parked"`
	Interrupted []Run      `json:"interrupted"`
	Consumers   []Consumer `json:"consumers"`
	// 7b-5 adds: Config *ConfigError
}

// Consumer is an event consumer whose last try failed: since when, and its
// latest error.
type Consumer struct {
	Name         string    `json:"name"`
	FailingSince time.Time `json:"failing_since"`
	Error        string    `json:"error"`
}
