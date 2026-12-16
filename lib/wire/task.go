package wire

import "time"

// PathAddTask is wisp add: POST AddTask, answered with Started.
const PathAddTask = "/v1/tasks/add"

// AddTask is POST PathAddTask's body: the task (empty, with Repos, for
// the one the caller's folder is in, which the Wisp-Cwd header gives),
// the base ref, the outcome line, the brief's text, which the client
// reads from its file, and whether --brief was given (an empty file is
// one), the repos (none, with a task, for the repo the caller's folder,
// Wisp-Cwd, is in), and --no-attach.
type AddTask struct {
	RunCommand
	Name       string   `json:"name"`
	Base       string   `json:"base"`
	About      string   `json:"about"`
	Brief      string   `json:"brief"`
	BriefGiven bool     `json:"brief_given,omitempty"`
	Repos      []string `json:"repos"`
	NoAttach   bool     `json:"no_attach,omitempty"`
}

// PathRemoveTask is wisp remove: POST RemoveTask, answered with Started.
const PathRemoveTask = "/v1/tasks/remove"

// TaskRef names the task, or the task's worktree (<task>/<repo>), that a
// command acts on, as its argument gives it. It travels in the body, not
// the path: a ref may hold a slash.
type TaskRef struct {
	Ref string `json:"ref"`
}

// RemoveTask is POST PathRemoveTask's body: what to remove, and wisp
// remove's --force, --allow-unpushed and --delete-branch.
type RemoveTask struct {
	RunCommand
	TaskRef
	Force         bool `json:"force,omitempty"`
	AllowUnpushed bool `json:"allow_unpushed,omitempty"`
	DeleteBranch  bool `json:"delete_branch,omitempty"`
}

// PathArchiveTask is wisp archive: POST ArchiveTask, answered with
// Started.
const PathArchiveTask = "/v1/tasks/archive"

// ArchiveTask is POST PathArchiveTask's body: the task to archive, ""
// for the one the caller is in (its folder, the Wisp-Cwd header, else its
// tmux session).
type ArchiveTask struct {
	RunCommand
	TaskRef
}

// PathRenameTask is wisp rename: POST RenameTask, answered with Started.
const PathRenameTask = "/v1/tasks/rename"

// RenameTask is POST PathRenameTask's body: the task to rename, its new
// name (To), and wisp rename's --branch.
type RenameTask struct {
	RunCommand
	TaskRef
	To     string `json:"to"`
	Branch bool   `json:"branch,omitempty"`
}

// Said is what a command that runs no workflow answers: the lines to say,
// each on its stream, the config's warnings first.
type Said struct {
	Lines []Line `json:"lines,omitempty"`
}

// PathAboutTask is wisp about: POST About, answered with Said.
const PathAboutTask = "/v1/tasks/about"

// About is POST PathAboutTask's body: the task (empty for the caller's
// own), its outcome line, or Clear to take it away. The line is on one
// line already.
type About struct {
	TaskRef
	Text  string `json:"text,omitempty"`
	Clear bool   `json:"clear,omitempty"`
}

// PathDoneTask is wisp done: POST Done, answered with Said.
const PathDoneTask = "/v1/tasks/done"

// Done is POST PathDoneTask's body: the task (empty for the caller's
// own), why it is ready to remove, or Clear to take the mark away.
type Done struct {
	TaskRef
	Reason string `json:"reason,omitempty"`
	Clear  bool   `json:"clear,omitempty"`
}

// PathTitle is wisp title: POST Title, answered with Said.
const PathTitle = "/v1/agents/title"

// Title is POST PathTitle's body: the name for the conversation of the
// agent in the caller's pane, on one line already. Which pane is the
// caller's is wispd's to decide.
type Title struct {
	Name string `json:"name"`
}

// Task is a task as the reads show it: view.Item on the wire, with the same
// fields and the same JSON names.
type Task struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Session     string       `json:"session"`
	Folder      string       `json:"folder"`
	Outcome     string       `json:"outcome"`
	Line        string       `json:"line"`
	LineIsTitle bool         `json:"line_is_title"`
	ParentID    string       `json:"parent_id,omitempty"`
	Parent      string       `json:"parent,omitempty"`
	SubTasks    []string     `json:"sub_tasks"`
	DoneReason  string       `json:"done_reason,omitempty"`
	DoneAt      time.Time    `json:"done_at,omitzero"`
	Live        bool         `json:"live"`
	Archived    bool         `json:"archived"`
	Dormant     bool         `json:"dormant"`
	Gone        bool         `json:"gone"`
	OldLayout   bool         `json:"old_layout"`
	Attention   string       `json:"attention"`
	Urgency     int          `json:"urgency"`
	Since       time.Time    `json:"since"`
	Number      int          `json:"number"`
	PortFirst   int          `json:"port_first"`
	PortLast    int          `json:"port_last"`
	Windows     []TaskWindow `json:"windows"`
	Repos       []TaskRepo   `json:"repos"`
	Agents      []TaskAgent  `json:"agents"`
	Run         TaskRun      `json:"run,omitzero"`
}

// TaskWindow is view.WindowRow on the wire.
type TaskWindow struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
}

// TaskRepo is view.RepoRow on the wire.
type TaskRepo struct {
	ID        string    `json:"id"`
	Repo      string    `json:"repo"`
	RepoURL   string    `json:"repo_url"`
	Name      string    `json:"name"`
	Address   string    `json:"address"`
	Path      string    `json:"path"`
	Branch    string    `json:"branch"`
	Created   time.Time `json:"created"`
	Archived  bool      `json:"archived"`
	Gone      bool      `json:"gone"`
	OldLayout bool      `json:"old_layout"`
	Setup     TaskSetup `json:"setup"`
}

// TaskSetup is view.SetupRow on the wire.
type TaskSetup struct {
	State      string    `json:"state"`
	Running    bool      `json:"running"`
	Failed     bool      `json:"failed"`
	Stale      bool      `json:"stale"`
	Rerun      bool      `json:"rerun"`
	StartedAt  time.Time `json:"started_at,omitzero"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
	ExitCode   int       `json:"exit_code"`
	Log        string    `json:"log,omitempty"`
}

// TaskAgent is view.AgentRow on the wire.
type TaskAgent struct {
	Pane       string    `json:"pane"`
	TmuxPane   string    `json:"tmux_pane"`
	Window     string    `json:"window"`
	Harness    string    `json:"harness"`
	Status     string    `json:"status"`
	Reason     string    `json:"reason,omitempty"`
	Glyph      string    `json:"glyph,omitempty"` // status.Glyph(Status, Reason): ! ? ✗ ✓ ●, "" for idle and none
	Said       string    `json:"said"`            // status.Describe(Status, Reason): "needs you (approval)", "working", "no status"
	Since      time.Time `json:"since"`
	Title      string    `json:"title,omitempty"`
	Recap      string    `json:"recap,omitempty"`
	RecapAt    time.Time `json:"recap_at,omitzero"`
	LastPrompt string    `json:"last_prompt,omitempty"`
	LastReply  string    `json:"last_reply,omitempty"`
}

// TaskRun is view.RunRow on the wire: a task's unfinished workflow run.
// State is "" when the task has none.
type TaskRun struct {
	ID        string    `json:"id"`
	DisplayID string    `json:"display_id"`
	Workflow  string    `json:"workflow"`
	State     string    `json:"state"`
	Activity  string    `json:"activity"`
	Reason    string    `json:"reason,omitempty"`
	Since     time.Time `json:"since"`
}

// Tasks is the reply to PathTasks.
type Tasks struct {
	Tasks []Task `json:"tasks"`
}

// TaskInfo is the reply to PathTask.
type TaskInfo struct {
	Task     Task   `json:"task"`
	Worktree string `json:"worktree,omitempty"` // the one worktree's qid, for `wisp info <task>/<repo>`
}

// PathLinkSkills is POST /v1/skills/link, which install-hooks sends so
// every task's skills are linked in wispd, for the tasks made before wisp
// linked them: SkillsLinked. No body. An agent is refused.
const PathLinkSkills = "/v1/skills/link" // POST, no body: SkillsLinked

// SkillsLinked is the reply to PathLinkSkills.
type SkillsLinked struct {
	Tasks []LinkedSkills `json:"tasks"` // tasks that linked something or warned, by name
}

// LinkedSkills is one task's part of SkillsLinked. Linked is the skill
// links the task holds afterwards, and Changed says a link was made,
// pointed elsewhere or removed (a task that only has Warnings isn't).
type LinkedSkills struct {
	Name     string   `json:"name"`
	Linked   int      `json:"linked"`
	Changed  bool     `json:"changed,omitempty"`
	Warnings []string `json:"warnings,omitempty"` // what LinkSkills wrote for this task, a line each
}
