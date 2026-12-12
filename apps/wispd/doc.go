// Package wispd is the wispd daemon, which the wisp binary runs as
// `wisp _daemon`. Run keeps it to one per user, opens the store and
// migrates it before it listens (internal/compose), reads config.toml,
// serves its socket, drains the hook spool, and returns ErrRestart when
// wisp's executable, the socket file or wisp.db's file changes, or a client
// asks it to (POST /v1/restart), so launchd starts it again. Only wispd
// migrates the store: every other wisp process opens it with
// sqlite.OpenCurrent. 7b wires the domains and gateways in.
package wispd
