package api

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/lib/domain-orchestration/view"
)

// fill sets every field of v to a distinct non-zero value, rows included.
func fill(t *testing.T, v reflect.Value, n *int) {
	t.Helper()
	*n++
	switch v.Kind() {
	case reflect.String:
		v.SetString("s" + string(rune('a'+*n%26)) + string(rune('0'+*n%10)) + strings.Repeat("x", *n%3))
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
			fill(t, v.Field(i), n)
		}
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 2, 2)
		for i := range 2 {
			fill(t, s.Index(i), n)
		}
		v.Set(s)
	default:
		t.Fatalf("fill: unhandled kind %s", v.Kind())
	}
}

func filledItem(t *testing.T) view.Item {
	var it view.Item
	n := 0
	fill(t, reflect.ValueOf(&it).Elem(), &n)
	return it
}

func TestWireTaskMatchesViewItem(t *testing.T) {
	it := filledItem(t)
	got, err := json.Marshal(TaskOf(it))
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("wire.Task JSON differs from view.Item's:\n got %s\nwant %s", got, want)
	}
}

func TestEmptyItemKeepsItsNullsAndZeroTimes(t *testing.T) {
	var it view.Item
	got, _ := json.Marshal(TaskOf(it))
	want, _ := json.Marshal(it)
	if string(got) != string(want) {
		t.Errorf("got %s, want %s", got, want)
	}
}
