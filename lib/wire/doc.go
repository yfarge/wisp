// Package wire holds the API's request, response, event and error types, which the apps and wispd share over the socket.
//
// It holds the version handshake (API, MinAPI and the Wisp-* headers), the error codes,
// the hook envelope, with what only a hook can read (its tmux socket, the pane's @ws_pane
// and the agent's process), and a hook's answer (HookAnswer): what the hook prints,
// which of the tokens it named in Wisp-Held-Tokens don't hold, and the error a wisp
// pane command met. A pane command is a hook of harness wisp, its payload a PaneHook. An envelope never carries a
// token's secret. Of wisp's packages it imports only `common/errs`.
package wire
