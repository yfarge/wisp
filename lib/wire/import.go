package wire

// PathImport is wisp import: POST Import, answered with Said. wispd
// imports the old JSON records as it starts, so it finds none unless more
// came since.
const PathImport = "/v1/import"

// Import is POST PathImport's body: --dry-run, which says what it would
// import and adopt and changes nothing.
type Import struct {
	DryRun bool `json:"dry_run,omitempty"`
}
