package wire

// wisp migrate moves each task of the old layout in a run of its own,
// which the client starts and watches one at a time, as it plans them.

// PathMigrate is wisp migrate's plan: GET, with a name=<old>=<new>
// parameter for each --name, answered with MigratePlan. Without --yes
// the client says it and stops.
const PathMigrate = "/v1/migrate"

// PathMigrateUndo finishes the migrate runs whose undo is under way: POST
// RunCommand, answered with MigrateDone, whose Undos are those runs, for
// the client to follow to their ends, and whose Stuck are the tasks of
// those wispd couldn't take on.
const PathMigrateUndo = "/v1/migrate/undo"

// PathMigrateRun moves one task: POST MigrateTask, answered with Started.
const PathMigrateRun = "/v1/migrate/run"

// PathMigrateTrash moves the old trash into the trash: POST RunCommand,
// answered with MigrateDone, whose Moved is how many entries moved.
const PathMigrateTrash = "/v1/migrate/trash"

// MigratePlan is what wisp migrate moves (Steps, in order), the warnings
// its --name flags gave (Lines), the tasks folder, the old root and the
// trash, the old trash's entries, which move into the trash, and what in
// the old root wisp doesn't manage.
type MigratePlan struct {
	Steps     []MigrateStep `json:"steps"`
	TasksDir  string        `json:"tasks_dir"`
	OldRoot   string        `json:"old_root"`
	TrashDir  string        `json:"trash_dir"`
	Trash     []string      `json:"trash,omitempty"`
	Unmanaged []string      `json:"unmanaged,omitempty"`
	Lines     []Line        `json:"lines,omitempty"`
}

// MigrateStep is one task wisp migrate moves (migrate.Step on the wire):
// its id and its name once moved (Task), what it is called now (OldName),
// where it moves from and to, and its folder once moved; why it is
// skipped ("" to move); whether its session runs (Live); whether a run
// cut short moved its records already (Finish); whether it moves under
// another name (Renamed); whether the caller runs in its session (Own);
// the display id of its migrate run whose undo is under way; and the
// display id of its migrate run under way (Going), which wisp migrate
// follows to its end rather than start another.
type MigrateStep struct {
	TaskID  string `json:"task_id"`
	Task    string `json:"task"`
	OldName string `json:"old_name"`
	From    string `json:"from"`
	To      string `json:"to"`
	Folder  string `json:"folder"`
	Skip    string `json:"skip,omitempty"`
	Live    bool   `json:"live,omitempty"`
	Finish  bool   `json:"finish,omitempty"`
	Renamed bool   `json:"renamed,omitempty"`
	Own     bool   `json:"own,omitempty"`
	Undoing string `json:"undoing,omitempty"`
	Going   string `json:"going,omitempty"`
}

// MigrateTask is POST PathMigrateRun's body: the task to move (its qid),
// and wisp migrate's --name flags, each <old>=<new>.
type MigrateTask struct {
	RunCommand
	Task  string   `json:"task"`
	Names []string `json:"names,omitempty"`
}

// MigrateDone is what PathMigrateUndo and PathMigrateTrash did: the lines
// they say, each on its stream; the undos under way, for the client to
// follow; the tasks (qids) whose undo wispd couldn't take on; how many of
// the old trash's entries moved.
type MigrateDone struct {
	Lines []Line        `json:"lines,omitempty"`
	Undos []MigrateUndo `json:"undos,omitempty"`
	Stuck []string      `json:"stuck,omitempty"`
	Moved int           `json:"moved"`
}

// MigrateUndo is a migrate run whose undo is under way in wispd (Run,
// Following), which the client follows to its end, and its task: its
// qid (TaskID) and its name. Once the undo has ended it, cancelled or
// failed, the task moves in a fresh run; else it is skipped.
type MigrateUndo struct {
	Run    Started `json:"run"`
	TaskID string  `json:"task_id"`
	Task   string  `json:"task"`
}
