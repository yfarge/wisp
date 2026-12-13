package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// withParkedAndInterrupted seeds a parked run (1), an interrupted one (2,
// a running run whose owner is dead), a live one (3) and a completed one (4).
func withParkedAndInterrupted(t *testing.T) func(st *sqlite.Store) {
	return func(st *sqlite.Store) {
		parked := runAt(1, run.Parked, run.Owner{})
		parked.Reason = "the push was refused"
		for _, r := range []run.Run{
			parked,
			runAt(2, run.Running, run.Owner{PID: 200, Started: "Sat Dec 12 08:00:00 2026"}),
			runAt(3, run.Running, live),
			runAt(4, run.Completed, run.Owner{}),
		} {
			if err := run.Insert(st.DB, r); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestDoctorListsParkedAndInterruptedRuns(t *testing.T) {
	d := fixture(t, withParkedAndInterrupted(t))
	var got wire.Doctor
	if err := d.get(t, d.home, wire.PathDoctor, &got); err != nil {
		t.Fatal(err)
	}
	id := func(n uint64) string { return qidtest.ID[qid.Run](n).DisplayID() }
	if len(got.Parked) != 1 || got.Parked[0].DisplayID != id(1) || got.Parked[0].Reason != "the push was refused" {
		t.Errorf("Parked = %+v, want run 1 with its reason", got.Parked)
	}
	if len(got.Interrupted) != 1 || got.Interrupted[0].DisplayID != id(2) || got.Interrupted[0].State != "interrupted" {
		t.Errorf("Interrupted = %+v, want run 2", got.Interrupted)
	}
}

func TestDoctorReportsTheBuildAndSchema(t *testing.T) {
	d := fixture(t)
	var got wire.Doctor
	if err := d.get(t, d.home, wire.PathDoctor, &got); err != nil {
		t.Fatal(err)
	}
	if got.Version.Build != build || got.Version.PID == 0 || got.Version.API != wire.API || got.Version.Started.IsZero() {
		t.Errorf("Version = %+v, want this daemon's", got.Version)
	}
	if got.Schema != sqlite.Schema() {
		t.Errorf("Schema = %d, want %d", got.Schema, sqlite.Schema())
	}
}

// With nothing to report, the lists are [] and not null, and every field
// has its JSON tag.
func TestDoctorRepliesWithEmptyListsAndTaggedFields(t *testing.T) {
	d := fixture(t)
	code, body := d.status(t, wire.PathDoctor)
	if code != http.StatusOK {
		t.Fatalf("status %d: %s", code, body)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"version", "schema", "parked", "interrupted", "consumers"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("reply lacks %q: %s", k, body)
		}
	}
	if string(raw["parked"]) != "[]" || string(raw["interrupted"]) != "[]" || string(raw["consumers"]) != "[]" {
		t.Errorf("parked %s, interrupted %s, consumers %s; want []", raw["parked"], raw["interrupted"], raw["consumers"])
	}
}
