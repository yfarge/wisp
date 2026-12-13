package trash

import (
	"errors"
	"reflect"
	"testing"
)

func TestPurgeRunsAtBackgroundPriorityWhereItCan(t *testing.T) {
	found := func(string) (string, error) { return "/usr/sbin/taskpolicy", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	if got, want := PurgeCommand("/u/bin/wisp", found), []string{"/usr/sbin/taskpolicy", "-b", "/u/bin/wisp", "_purge"}; !reflect.DeepEqual(got, want) {
		t.Errorf("with taskpolicy: %q, want %q", got, want)
	}
	if got, want := PurgeCommand("/u/bin/wisp", missing), []string{"/u/bin/wisp", "_purge"}; !reflect.DeepEqual(got, want) {
		t.Errorf("without taskpolicy: %q, want %q", got, want)
	}
}
