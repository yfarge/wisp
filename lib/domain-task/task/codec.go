package task

import (
	"time"

	"wisp/lib/domain-task/task/internal/db"
	"wisp/lib/gateway/sqlite"
)

// fromRow reads a task's row with its number. A NULL about, parent or done
// reason reads as "", and a NULL done time as the zero time.
func fromRow(r db.TasksWithNumberRow) Task {
	return Task{
		ID: ID(r.ID), Name: r.Name, Folder: r.Folder, Number: int(r.Number), About: sqlite.Text(r.About),
		ParentID: ID(sqlite.Text(r.ParentID)), DoneReason: sqlite.Text(r.DoneReason), DoneAt: sqlite.Time(r.DoneAt),
	}
}

// insertParams is a new task's row: its qid, that qid's display id, and the
// time it was made, and its parent ("" for none). It has no outcome line
// and no migrate progress yet.
func insertParams(id ID, name, folder string, createdAt time.Time, parent ID) db.InsertTaskParams {
	return db.InsertTaskParams{
		ID: string(id), DisplayID: id.DisplayID(), Name: name, Folder: folder, CreatedAt: sqlite.Stamp(createdAt),
		ParentID: sqlite.NullText(string(parent)),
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

// migrateNameParams records the name a task is moving under, as given (even empty).
func migrateNameParams(id ID, name string) db.SetMigrateNameParams {
	return db.SetMigrateNameParams{MigrateName: sqlite.Value(name), ID: string(id)}
}

// byIDParams reads the task with this id. An empty id is still a filter,
// which no task matches; only allTasks leaves the filters NULL.
func byIDParams(id ID) db.TasksWithNumberParams {
	return db.TasksWithNumberParams{ID: sqlite.Value(string(id))}
}

// byNameParams reads the task with this name. An empty name matches no
// task.
func byNameParams(name string) db.TasksWithNumberParams {
	return db.TasksWithNumberParams{Name: sqlite.Value(name)}
}

// doneParams sets a task's done mark: an empty reason and a zero time are
// NULL, which clears it.
func doneParams(id ID, reason string, at time.Time) db.SetDoneParams {
	return db.SetDoneParams{DoneReason: sqlite.NullText(reason), DoneAt: sqlite.NullTime(at), ID: string(id)}
}
