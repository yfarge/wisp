package view_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/lib/domain-orchestration/view"
)

// Item and its rows hold only Go's built-in types, time.Time and view's
// own row types, each field tagged for JSON (Decision 1): stage 7 moves
// them into wire unchanged.
func TestItemCarriesNoDomainTypes(t *testing.T) {
	viewPkg := reflect.TypeOf(view.Item{}).PkgPath()
	seen := map[reflect.Type]bool{}
	var walk func(typ reflect.Type, path string)
	walk = func(typ reflect.Type, path string) {
		if seen[typ] {
			return
		}
		seen[typ] = true
		for i := range typ.NumField() {
			f := typ.Field(i)
			at := path + "." + f.Name
			if f.Anonymous {
				t.Errorf("%s is embedded", at)
			}
			if f.IsExported() {
				if tag := f.Tag.Get("json"); tag == "" || strings.HasPrefix(tag, ",") || tag == "-" {
					t.Errorf("%s has no JSON name: %q", at, tag)
				}
			}
			ft := f.Type
			if ft.Kind() == reflect.Slice {
				ft = ft.Elem()
			}
			switch {
			case ft == reflect.TypeOf(time.Time{}):
			case ft.PkgPath() == viewPkg && ft.Kind() == reflect.Struct:
				walk(ft, ft.Name())
			case ft.PkgPath() == "" && ft.Kind() != reflect.Struct && ft.Kind() != reflect.Map &&
				ft.Kind() != reflect.Pointer && ft.Kind() != reflect.Interface && ft.Kind() != reflect.Slice:
			default:
				t.Errorf("%s is a %s, not a built-in, time.Time or a view row", at, f.Type)
			}
		}
	}
	walk(reflect.TypeOf(view.Item{}), "Item")
	for _, row := range []string{"Item", "WindowRow", "RepoRow", "SetupRow", "AgentRow"} {
		found := false
		for typ := range seen {
			if typ.Name() == row {
				found = true
			}
		}
		if !found {
			t.Errorf("the walk never reached %s", row)
		}
	}
}
