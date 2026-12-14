package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// write answers each errs code with its status, and the error's text.
func TestWriteAnswersEachCodeWithItsStatus(t *testing.T) {
	tests := []struct {
		err    error
		status int
	}{
		{errs.New(errs.Usage, "bad"), http.StatusBadRequest},
		{errs.New(errs.NotFound, "bad"), http.StatusNotFound},
		{errs.New(errs.RefusedForAgent, "bad"), http.StatusForbidden},
		{errs.New(errs.Conflict, "bad"), http.StatusConflict},
		{errs.New(errs.Parked, "bad"), http.StatusConflict},
		{errs.New(errs.Internal, "bad"), http.StatusInternalServerError},
		{fmt.Errorf("wrapped: %w", errs.New(errs.NotFound, "bad")), http.StatusNotFound},
		{errors.New("bad"), http.StatusInternalServerError}, // no code is internal
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		write(rec, nil, tt.err)
		var got wire.Error
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("%v: %v", tt.err, err)
		}
		if rec.Code != tt.status || got.Code != string(errs.CodeOf(tt.err)) || got.Message != tt.err.Error() {
			t.Errorf("%v: %d %+v, want %d %s", tt.err, rec.Code, got, tt.status, errs.CodeOf(tt.err))
		}
	}
	rec := httptest.NewRecorder()
	write(rec, wire.Tasks{Tasks: []wire.Task{}}, nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"tasks":[]}` {
		t.Errorf("no error: %d %s", rec.Code, rec.Body)
	}
}

// A read that runs into a damaged database answers with the recovery
// steps, as a command opening the store gives them.
func TestAReadOfADamagedDatabaseGivesTheRecoverySteps(t *testing.T) {
	d := damaged(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, wire.PathRuns, nil)
	d.runs(rec, req)
	var got wire.Error
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusInternalServerError || got.Code != wire.CodeInternal ||
		!strings.Contains(got.Message, "damaged") || !strings.Contains(got.Message, "wisp db restore") {
		t.Errorf("GET %s on a damaged database: %d %+v", wire.PathRuns, rec.Code, got)
	}
}

// wisp explain on a damaged database gives the recovery steps, as the
// command gave them when it opened the store, not "no panes recorded".
func TestExplainOfADamagedDatabaseGivesTheRecoverySteps(t *testing.T) {
	d := damaged(t)
	rec := httptest.NewRecorder()
	d.explain(rec, httptest.NewRequest(http.MethodGet, wire.PathExplain+"%253", nil))
	var got wire.Error
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusInternalServerError || got.Code != wire.CodeInternal ||
		!strings.Contains(got.Message, "damaged") || !strings.Contains(got.Message, "wisp db restore") {
		t.Errorf("GET %s on a damaged database: %d %+v", wire.PathExplain, rec.Code, got)
	}
}

// damaged is Deps over a store whose workflow runs' pages are damaged
// where opening it doesn't read.
func damaged(t *testing.T) Deps {
	t.Helper()
	p := filepath.Join(t.TempDir(), "wisp.db")
	st, err := sqlite.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	for n := uint64(1); n <= 200; n++ {
		id := qidtest.ID[qid.Run](n)
		r := run.Run{ID: id, DisplayID: id.DisplayID(), Workflow: "remove", Version: 1, TaskID: qidtest.ID[qid.Task](n).Qid(),
			Task: "T", Caller: actor.Actor{Kind: actor.User}, State: run.Running, Reason: strings.Repeat("x", 500)}
		if err := run.Insert(st.DB, r); err != nil {
			t.Fatal(err)
		}
	}
	st.Close() // checkpoints the WAL into the file
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := f.Stat()
	if _, err := f.WriteAt([]byte(strings.Repeat("\xff", 4096)), fi.Size()-3*4096); err != nil { // a page near the end: runs
		t.Fatal(err)
	}
	f.Close()
	if st, err = sqlite.Open(p); err != nil {
		t.Fatalf("Open saw the damage already (the test needs damage it doesn't read): %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return Deps{Store: st, Alive: func(run.Owner) (bool, error) { return false, nil }}
}
