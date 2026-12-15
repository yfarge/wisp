package client_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/common/errs"
	"wisp/lib/gateway/launchd/launchdtest"
	"wisp/lib/wire"
)

// ReadQueue gives wispd's queue, and kicks nothing when wispd answers.
func TestReadQueueGivesWispdsQueue(t *testing.T) {
	f := launchdtest.NewFake(t)
	want := wire.Queue{Line: "2 waiting", Waiting: []wire.QueueItem{{Pane: "%5", Task: "feat-x", Status: "needs_you"}}}
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != wire.PathQueue {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(want)
	}))
	got, err := p.ReadQueue(time.Second)
	if err != nil || got.Line != want.Line || len(got.Waiting) != 1 || got.Waiting[0].Task != "feat-x" {
		t.Fatalf("ReadQueue = %+v, %v; want %+v", got, err, want)
	}
	noKick(t, f, p)
}

// A miss kicks launchd, without waiting for it, so wispd starts for the
// next read.
func TestReadQueueKicksLaunchdOnAMiss(t *testing.T) {
	f := launchdtest.NewFake(t)
	p := clienttest.Paths(t) // nothing listens
	if _, err := p.ReadQueue(100 * time.Millisecond); !client.Missed(err) {
		t.Fatalf("ReadQueue with wispd down = %v, want a miss", err)
	}
	f.WaitCalls(1)
	if n := f.Kicked(); n != 1 {
		t.Errorf("launchctl kickstart ran %d times, want 1", n)
	}
	if _, err := os.Stat(filepath.Join(p.Spool, "kicked")); err != nil {
		t.Errorf("no spool/kicked: %v", err)
	}
}

// wispd refusing the read is its answer, not a miss: no kick.
func TestReadQueueDoesntKickOnARefusal(t *testing.T) {
	f := launchdtest.NewFake(t)
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(wire.Error{Code: string(errs.RefusedForAgent), Message: "no"})
	}))
	if _, err := p.ReadQueue(time.Second); err == nil || client.Missed(err) {
		t.Fatalf("ReadQueue = %v, want wispd's refusal", err)
	}
	noKick(t, f, p)
}

// noKick fails the test when a kick was noted in p's spool/kicked, which
// KickQuietly writes before it kicks, or launchctl ran.
func noKick(t *testing.T, f *launchdtest.Fake, p client.Paths) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(p.Spool, "kicked")); !os.IsNotExist(err) {
		t.Errorf("spool/kicked: %v, want none", err)
	}
	if n := f.Kicked(); n != 0 {
		t.Errorf("launchctl kickstart ran %d times, want none", n)
	}
}
