// Package wire holds the API's request, response, event and error types, which the apps and wispd share over the socket.
//
// It holds the version handshake (API, MinAPI and the Wisp-* headers), the error codes,
// the hook envelope and the agent token's shape. Of wisp's packages it imports only `common/qid` and `common/errs`.
package wire
