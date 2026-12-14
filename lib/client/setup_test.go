package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/wire"
)

// A setup run's end goes to its run's finished route. wispd not taking it
// is a miss, as a hook's is: the setup window tries again, then spools it.
// A refusal is wispd's answer.
func TestSetupFinishedTellsAMissFromARefusal(t *testing.T) {
	var path string
	var got wire.SetupFinished
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.Method + " " + r.URL.EscapedPath()
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(wire.Said{})
	}))
	if err := client.New(p.Socket).SetupFinished(context.Background(), time.Second, "qid::setup_run:r", wire.SetupFinished{Exit: 3}); err != nil {
		t.Fatal(err)
	}
	if path != "POST /v1/setup/qid::setup_run:r/finished" || got.Exit != 3 {
		t.Errorf("wispd saw %s with %+v, want POST /v1/setup/qid::setup_run:r/finished, exit 3", path, got)
	}

	refused := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(wire.Error{Code: "refused_for_agent", Message: "no"})
	}))
	err := client.New(refused.Socket).SetupFinished(context.Background(), time.Second, "r", wire.SetupFinished{})
	var we *wire.Error
	if errors.Is(err, client.ErrMissed) || !errors.As(err, &we) {
		t.Errorf("a refusal = %v, want wispd's error", err)
	}

	err = client.New(clienttest.Paths(t).Socket).SetupFinished(context.Background(), time.Second, "r", wire.SetupFinished{})
	if !errors.Is(err, client.ErrMissed) {
		t.Errorf("no wispd: err = %v, want a miss", err)
	}
}
