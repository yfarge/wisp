package task

import (
	"database/sql"
	"time"

	"wisp/lib/domain-task/task/internal/db"
	"wisp/lib/gateway/sqlite"
)

// fromRow reads a task's row with its number. A NULL about reads as "".
func fromRow(r db.TasksWithNumberRow) Task {
	return Task{ID: ID(r.ID), Name: r.Name, Folder: r.Folder, Number: int(r.Number), About: sqlite.Text(r.About)}
}

// insertParams is a new task's row: its qid, that qid's display id, and the
// time it was made. It has no outcome line and no migrate progress yet.
func insertParams(id ID, name, folder string, createdAt time.Time) db.InsertTaskParams {
	return db.InsertTaskParams{
		ID: string(id), DisplayID: id.DisplayID(), Name: name, Folder: folder, CreatedAt: sqlite.Stamp(createdAt),
	}
}

// aboutParams sets a task's outcome line: empty is NULL.
func aboutParams(id ID, about string) db.SetAboutParams {
	return db.SetAboutParams{About: sqlite.NullText(about), ID: string(id)}
}

// migrateStateFromRow reads a task's migrate progress. A NULL migrate_name
// reads as "".
func migrateStateFromRow(r db.MigrateStateRow) MigrateState {
	return MigrateState{Rebuild: r.MigrateRebuild, Finish: r.MigrateFinish, Name: sqlite.Text(r.MigrateName)}
}

// migrateNameParams records the name a task is moving under: empty is NULL.
func migrateNameParams(id ID, name string) db.SetMigrateNameParams {
	return db.SetMigrateNameParams{MigrateName: sqlite.NullText(name), ID: string(id)}
}

// byIDParams reads the task with this id. An empty id is still a filter,
// which no task matches; only allTasks leaves the filters NULL.
func byIDParams(id ID) db.TasksWithNumberParams {
	return db.TasksWithNumberParams{ID: sql.NullString{String: string(id), Valid: true}}
}

// byNameParams reads the task with this name. An empty name matches no
// task.
func byNameParams(name string) db.TasksWithNumberParams {
	return db.TasksWithNumberParams{Name: sql.NullString{String: name, Valid: true}}
}
