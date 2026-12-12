package command

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/wire"
)

func fillValue(t *testing.T, v reflect.Value, n *int) {
	t.Helper()
	*n++
	switch v.Kind() {
	case reflect.String:
		v.SetString("v" + string(rune('a'+*n%26)) + string(rune('0'+*n%10)))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(int64(*n))
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(time.Time{}) {
			v.Set(reflect.ValueOf(time.Date(2026, 1, 1, 0, 0, *n, 0, time.UTC)))
			return
		}
		for i := range v.NumField() {
			fillValue(t, v.Field(i), n)
		}
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 2, 2)
		for i := range 2 {
			fillValue(t, s.Index(i), n)
		}
		v.Set(s)
	default:
		t.Fatalf("unhandled kind %s", v.Kind())
	}
}

// itemOf undoes api.TaskOf: command can't import wispd, so the wire Task
// comes from the Item's JSON, which the wispd test shows is the same.
func TestItemOfUndoesTaskOf(t *testing.T) {
	var it view.Item
	n := 0
	fillValue(t, reflect.ValueOf(&it).Elem(), &n)
	data, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	var w wire.Task
	if err := json.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	if got := itemOf(w); !reflect.DeepEqual(got, it) {
		t.Errorf("itemOf(wire) = %+v\nwant %+v", got, it)
	}
}

func TestRunOfSaysInterrupted(t *testing.T) {
	w := wire.Run{DisplayID: "r1", State: "interrupted", OwnerPID: 7}
	r, interrupted := runOf(w)
	if !interrupted || r.State != run.Running || r.Owner.PID != 7 {
		t.Errorf("runOf = %+v, %v", r, interrupted)
	}
	w.Activities = []wire.Activity{{Seq: 1, State: string(activity.Undone)}}
	if r, _ := runOf(w); r.State != run.Undoing {
		t.Errorf("an interrupted undo reads as %q, want undoing", r.State)
	}
	if r, interrupted := runOf(wire.Run{State: "parked"}); interrupted || r.State != run.Parked {
		t.Errorf("a parked run = %+v, %v", r, interrupted)
	}
}

func TestFromWireKeepsTheCode(t *testing.T) {
	for _, c := range errs.Codes() {
		err := fromWire(&wire.Error{Code: string(c), Message: "m"})
		if errs.CodeOf(err) != c || err.Error() != "m" {
			t.Errorf("%s: got %v with code %s", c, err, errs.CodeOf(err))
		}
	}
	for _, code := range []string{wire.CodeAPIMismatch, wire.CodeNotOwner, "something_new"} {
		err := fromWire(&wire.Error{Code: code, Message: "m"})
		if errs.CodeOf(err) != errs.Internal || err.Error() != "wispd: m" {
			t.Errorf("%s: got %v with code %s", code, err, errs.CodeOf(err))
		}
	}
	plain := errors.New("plain")
	if fromWire(plain) != plain {
		t.Error("a non-wire error must pass through")
	}
	if fromWire(nil) != nil {
		t.Error("nil must stay nil")
	}
}
