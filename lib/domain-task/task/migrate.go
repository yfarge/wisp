package task

import (
	"strings"

	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-task/task/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Move is how wisp migrate moves a task from the old layout: the folder
// From goes to To, and the task, named Name, has Folder as its folder
// after. For a task, To is Folder. A lone worktree (Repo is its repo's
// name) becomes a task's one worktree: From is the worktree, To is
// Folder/<repo>, its agents go to the task folder, as a task's agents
// run there, and its other windows are named <repo>:<window>, as a task
// names them.
type Move struct {
	Name, From, To, Folder string
	Repo                   string
	// AgentWindow reports whether a window is an agent's, which keeps its
	// name and whose panes at the worktree go to the task folder.
	AgentWindow func(window string) bool
}

// Path is where a recorded path goes: agent is for an agent's folder,
// which goes to the task folder when it was the lone worktree itself.
func (m Move) Path(p string, agent bool) string {
	if agent && p == m.From && m.From != "" {
		return m.Folder
	}
	return MovePath(p, m.From, m.To)
}

// Window is a window's name after the move.
func (m Move) Window(name string) string {
	if m.Repo == "" || strings.Contains(name, ":") || (m.AgentWindow != nil && m.AgentWindow(name)) {
		return name
	}
	return m.Repo + ":" + name
}

// Migrate records a task's move into the new layout, in the caller's
// transaction: its name and folder (a task now), and e, the migrated
// event, so the move is recorded exactly once. The caller moves its
// worktrees' paths (worktree.SetPlace), renames the session
// (session.Rename) and moves the snapshot's windows and folders
// (snapshot.MoveDirs) and its agents' folders (agent.MoveResumeDirs) in
// that transaction too. The task is left marked unfinished (FinishMigrate
// clears it): its settings and session are still to do.
func Migrate(tx sqlite.Tx, taskID ID, m Move, e eventlog.Event) error {
	if err := db.New(tx).MigrateTask(background, db.MigrateTaskParams{Name: m.Name, Folder: m.Folder, ID: string(taskID)}); err != nil {
		return err
	}
	return eventlog.Record(tx, e)
}

// MigrateState is wisp migrate's progress on a task.
type MigrateState struct {
	Rebuild bool   // migrate stopped its session, to build it again once moved
	Finish  bool   // its records moved; its settings and session are still to do
	Name    string // the name it's moving under, once a move began
}

// GetMigrateState reads a task's migrate progress.
func GetMigrateState(st *sqlite.Store, taskID ID) (MigrateState, error) {
	r, err := db.New(st.DB).MigrateState(background, string(taskID))
	if err != nil {
		return MigrateState{}, err
	}
	return migrateStateFromRow(r), nil
}

// SetMigrateName records the name a task is moving under, before anything
// moves.
func SetMigrateName(st *sqlite.Store, taskID ID, name string) error {
	return db.New(st.DB).SetMigrateName(background, migrateNameParams(taskID, name))
}

// SetMigrateRebuild marks a task's session to be built again once the task
// has moved: migrate is about to stop it.
func SetMigrateRebuild(st *sqlite.Store, taskID ID) error {
	return db.New(st.DB).SetMigrateRebuild(background, string(taskID))
}

// FinishMigrate clears a task's migrate progress: its move is done.
func FinishMigrate(st *sqlite.Store, taskID ID) error {
	return db.New(st.DB).FinishMigrate(background, string(taskID))
}
