package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"

	"wisp/apps/wispd/internal/caller"
	"wisp/lib/wire"
)

// peerRead is what ConnContext learned about a connection's peer.
type peerRead struct {
	peer caller.Peer
	err  error
}

type peerKey struct{}

// connContext reads the peer once per connection.
func (s *Server) connContext(ctx context.Context, c net.Conn) context.Context {
	p, err := s.cfg.PeerOf(c)
	return context.WithValue(ctx, peerKey{}, peerRead{p, err})
}

// peerOf returns the peer connContext read for r's connection. A request
// that didn't come through Serve has none, and is refused like an unreadable one.
func peerOf(r *http.Request) (caller.Peer, error) {
	pr, ok := r.Context().Value(peerKey{}).(peerRead)
	if !ok {
		return caller.Peer{}, fmt.Errorf("no peer was read for this connection")
	}
	return pr.peer, pr.err
}

// maxUnreadBody is how much of a request's body readsBody reads after its
// handler. A body larger than that is cut short, and its client's write
// may fail.
const maxUnreadBody = 8 << 20

// readsBody reads what is left of the request's body once next has
// answered, up to maxUnreadBody. A refusal (403, 426, or a route's own)
// answers without reading the body, and the server would then close the
// connection with the body unread: a client still writing a large one,
// such as a start with a big environment, gets a broken pipe ("socket is
// not connected" on macOS) and never reads the refusal's reason.
func readsBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, maxUnreadBody))
	})
}

// withHeaders puts the daemon's build and API on every reply, errors included.
func (s *Server) withHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set(wire.HeaderBuild, s.cfg.Build)
		h.Set(wire.HeaderAPI, strconv.Itoa(wire.API))
		h.Set(wire.HeaderMinAPI, strconv.Itoa(wire.MinAPI))
		next.ServeHTTP(w, r)
	})
}

// ownerOnly refuses every uid but the daemon's, and a peer it couldn't read,
// with 403 not_owner. Health and version are refused too.
func (s *Server) ownerOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := peerOf(r)
		if err != nil {
			s.cfg.Logf("refused %s %s: can't read the caller's uid (%v); %s", r.Method, r.URL.Path, err, claimed(r))
			writeError(w, http.StatusForbidden, wire.CodeNotOwner, "wispd can't tell who is calling")
			return
		}
		if p.UID != s.cfg.UID {
			s.cfg.Logf("refused %s %s from uid %d pid %d: wispd serves only uid %d; %s", r.Method, r.URL.Path, p.UID, p.PID, s.cfg.UID, claimed(r))
			writeError(w, http.StatusForbidden, wire.CodeNotOwner, fmt.Sprintf("wispd serves only uid %d", s.cfg.UID))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// checkAPI refuses a client whose Wisp-API is outside [MinAPI, API] with
// 426 api_mismatch. Health and version answer any API, so a client of any
// build can learn what the daemon runs.
func (s *Server) checkAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == wire.PathHealth || r.URL.Path == wire.PathVersion {
			next.ServeHTTP(w, r)
			return
		}
		sent := r.Header.Get(wire.HeaderAPI)
		api, err := strconv.Atoi(sent)
		if err != nil || !wire.Accepts(wire.MinAPI, wire.API, api) {
			p, _ := peerOf(r)
			s.cfg.Logf("refused %s %s from uid %d pid %d: API %q is outside %d to %d; %s", r.Method, r.URL.Path, p.UID, p.PID, sent, wire.MinAPI, wire.API, claimed(r))
			writeError(w, http.StatusUpgradeRequired, wire.CodeAPIMismatch,
				fmt.Sprintf("wispd serves API %d to %d; the client sent %q", wire.MinAPI, wire.API, sent))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withEvidence puts the caller's evidence into the request's context.
func (s *Server) withEvidence(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := peerOf(r) // ownerOnly has already refused a peer it couldn't read
		ev := caller.FromRequest(r, p)
		next.ServeHTTP(w, r.WithContext(caller.WithEvidence(r.Context(), ev)))
	})
}

// claimed names the agent token a refused request claims, never the token itself.
func claimed(r *http.Request) string {
	return caller.FromRequest(r, caller.Peer{}).Token.String()
}
