// Package wire holds the API's request, response, event and error types, which the apps and wispd share over the socket.
//
// It holds the version handshake (API, MinAPI and the Wisp-* headers), the error codes,
// the hook envelope, with what only a hook can read (its tmux socket, the pane's @ws_pane
// and the agent's process), and a hook's answer (HookAnswer): what the hook prints,
// which of the tokens it named in Wisp-Held-Tokens don't hold, and the error a wisp
// pane command met. A pane command is a hook of harness wisp, its payload a PaneHook. The router's call (RouterCall, POST /v1/router) and wispd's answer (RouterAnswer: each repo's hooks, settings error and rule) are here too, as are the router's own envelopes, of harness router: its blocks (RouterBlocked), its failures (RouterFailed) and a spooled PostToolUse (RouterPostToolUse). A command endpoint takes a RunCommand and answers Started, with the lines to say first and, for wisp add (AddTask, POST /v1/tasks/add), the session to attach to; for wisp remove (RemoveTask, POST /v1/tasks/remove), whether the run closes the caller's own window (InOwnSession), when the caller leaves it to wispd unwatched; for wisp archive (ArchiveTask, POST /v1/tasks/archive), whether it stops the caller's own session (InOwnSession) likewise. wisp rename is RenameTask (POST /v1/tasks/rename): the task, its new name (To) and --branch. wispd answers such a start within StartWithin, starting nothing when its checks take longer; a refusal carries the lines to say before it (Error.Lines), the config's warnings and what the command's checks said. An envelope never carries a
// token's secret. Of wisp's packages it imports only `common/errs`.
package wire
