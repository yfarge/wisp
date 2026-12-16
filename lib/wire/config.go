package wire

// PathConfig is GET /v1/config: ConfigReport, config.toml as wispd reads
// it at the request.
const PathConfig = "/v1/config" // GET: ConfigReport

// ConfigReport is the reply to PathConfig: the tasks folder config.toml
// names, ~ expanded with wispd's home, and its warnings, which the CLI
// says on stderr. Error is set when the file doesn't decode, and then
// nothing else is.
type ConfigReport struct {
	TasksDir string   `json:"tasks_dir"`
	Warnings []string `json:"warnings,omitempty"` // a line each, no newline
	Error    string   `json:"error,omitempty"`    // the bare decode error; the CLI adds "failed to load config: "
}
