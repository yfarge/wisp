// Package taskhook runs the hook router of a task: each tool call's repos'
// hooks (Run). The settings file wisp writes into a task folder, which
// registers the router, is Claude's (lib/domain-agent/harness/claude's
// TaskSettings).
//
// Which repos a call is about, their hooks and their permission rules are
// decided by wispd (lib/domain-repo/permissions), which `wisp _hook` asks
// with POST /v1/router. Run takes that answer (Answer, which the router in
// apps/hooks converts from wire.RouterAnswer), runs each repo's hooks in the repo's
// folder with Claude Code's timeouts, and combines their answers with the
// rules' as the router always has: every block names its repo and hook,
// and the reasons of several repos are joined.
//
// It knows nothing of wisp's store, wispd or commands, and imports only
// gateway/claude, for a hook's shape and the settings file's place
// (claude.HookSpec, claude.SettingsFile): the caller gives it the answer
// and a way to run a hook. What
// happens with no answer is the caller's: on PreToolUse, `wisp _hook` asks
// you, and runs no hook; a PostToolUse wispd didn't answer is spooled, and
// its repos' hooks don't run.
package taskhook
