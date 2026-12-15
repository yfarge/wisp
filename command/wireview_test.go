package command

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"wisp/lib/domain-orchestration/view"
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

// TestItemOfUndoesTaskOf checks itemOf against a filled view.Item. command
// can't import wispd's api package, so the wire.Task is decoded from the
// Item's JSON, which the wispd test shows is what TaskOf produces.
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
