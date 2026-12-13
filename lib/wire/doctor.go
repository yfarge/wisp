package wire

// PathDoctor is GET /v1/doctor: Doctor, what wispd knows about itself and
// its runs.
const PathDoctor = "/v1/doctor"

// Doctor is the reply to PathDoctor, and what `wisp doctor` reports from.
// Parked and Interrupted are the runs in those states. Both are always
// lists, empty when there are none.
type Doctor struct {
	Version     Version `json:"version"`
	Schema      int     `json:"schema"` // the database schema wispd runs
	Parked      []Run   `json:"parked"`
	Interrupted []Run   `json:"interrupted"`
	// 7b-5 adds: Consumers []Consumer, Config *ConfigError
}
