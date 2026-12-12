// Package wispd is the wispd daemon, which the wisp binary runs as
// `wisp _daemon`. Run keeps it to one per user, serves its socket, drains
// the hook spool, and returns ErrRestart when wisp's executable or the
// socket file changes, or a client asks it to (POST /v1/restart), so
// launchd starts the new build. 7b wires the domains and gateways in.
package wispd
