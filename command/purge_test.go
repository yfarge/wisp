package command

import (
	"errors"
	"reflect"
	"testing"
)

func TestPurgeRunsAtBackgroundPriorityWhereItCan(t *testing.T) {
	found := func(string) (string, error) { return "/usr/sbin/taskpolicy", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	if got, want := purgeCommand("/u/bin/wisp", found), []string{"/usr/sbin/taskpolicy", "-b", "/u/bin/wisp", "_purge"}; !reflect.DeepEqual(got, want) {
		t.Errorf("with taskpolicy: %q, want %q", got, want)
	}
	if got, want := purgeCommand("/u/bin/wisp", missing), []string{"/u/bin/wisp", "_purge"}; !reflect.DeepEqual(got, want) {
		t.Errorf("without taskpolicy: %q, want %q", got, want)
	}
}

func TestPurgeLogLivesInTheStateFolder(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/s")
	if got := purgeLog(); got != "/s/wisp/logs/purge.log" {
		t.Errorf("purgeLog() = %s", got)
	}
}
