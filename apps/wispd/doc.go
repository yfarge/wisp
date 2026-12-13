// Package wispd is the wispd daemon, which the wisp binary runs as
// `wisp _daemon`. Run keeps it to one per user, opens the store and
// migrates it before it listens (internal/compose), reads config.toml,
// serves its socket, drains the hook spool, and returns ErrRestart when
// wisp's executable, the socket file or wisp.db's file changes, or a client
// asks it to (POST /v1/restart), so launchd starts it again. Only wispd
// migrates the store: every other wisp process opens it with
// sqlite.OpenCurrent. With no wisp.db it makes one, unless backups/ holds
// copies: then wisp.db was moved aside to be restored, and Run fails to
// start, logging why, rather than make an empty one hooks would write into.
//
// It serves reads (internal/api): GET /v1/tasks, every task's item as
// view.Assemble gives it; GET /v1/tasks/{ref}, the task a command's
// argument names (task.Resolve, in one read-only transaction, with the
// caller's Wisp-Cwd and the tmux session of its Wisp-Tmux-Pane, asked only
// when its Wisp-Tmux-Socket is wispd's own tmux server); GET /v1/runs
// (?all=1 for the ended ones too) and GET /v1/runs/{id}, where a run whose
// owner is gone reads as interrupted; and GET /v1/doctor, which `wisp doctor`
// prints: wispd's version, the schema it runs, and the parked and
// interrupted runs. A failure answers as wire.Error with
// its errs code, and a read that finds the database damaged gives the
// recovery steps. A tmux error while reading is logged once for each
// change of its text.
package wispd
