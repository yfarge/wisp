// Package permissions owns each repo's Claude settings as the router reads
// them: which repos a tool call is about (Targets), the hooks of a repo's
// settings that take the call, and what its permission rules decide of it
// (Route). Which calls could be about a repo at all, and where a file
// tool's path is, are Claude Code's facts (claude.MayTarget,
// claude.PathKey). wispd answers the router (POST /v1/router) with
// Route's result; the router runs the hooks itself (taskhook.Run).
package permissions
