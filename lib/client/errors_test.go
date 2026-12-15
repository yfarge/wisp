package client_test

import (
	"errors"
	"fmt"
	"testing"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/wire"
)

func TestFromWireKeepsKnownCodes(t *testing.T) {
	for _, c := range errs.Codes() {
		err := client.FromWire(&wire.Error{Code: string(c), Message: "m"})
		if errs.CodeOf(err) != c || err.Error() != "m" {
			t.Errorf("%s: got %v with code %s", c, err, errs.CodeOf(err))
		}
	}
	for _, code := range []string{wire.CodeAPIMismatch, wire.CodeNotOwner, "something_new"} {
		err := client.FromWire(&wire.Error{Code: code, Message: "m"})
		if errs.CodeOf(err) != errs.Internal || err.Error() != "wispd: m" {
			t.Errorf("%s: got %v with code %s", code, err, errs.CodeOf(err))
		}
	}
	plain := errors.New("plain")
	if client.FromWire(plain) != plain {
		t.Error("a non-wire error must pass through")
	}
	if client.FromWire(nil) != nil {
		t.Error("nil must stay nil")
	}
}

// A usage line wispd sends prints as the command's own would.
func TestFromWireKeepsAUsageLine(t *testing.T) {
	err := client.FromWire(&wire.Error{Code: string(errs.Usage), Message: "usage: wisp add <name>"})
	want := errs.UsageText("usage: wisp add <name>")
	if errs.CodeOf(err) != errs.Usage || err.Error() != want.Error() {
		t.Errorf("got %v (code %s), want %v", err, errs.CodeOf(err), want)
	}
}

// Refused is wispd's answer refusing the request; a miss, or wispd's own
// failure, isn't.
func TestRefusedIsWispdsAnswerNotAMiss(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"not found", &wire.Error{Code: string(errs.NotFound), Message: "m"}, true},
		{"wrapped conflict", fmt.Errorf("x: %w", &wire.Error{Code: string(errs.Conflict), Message: "m"}), true},
		{"internal", &wire.Error{Code: string(errs.Internal), Message: "m"}, false},
		{"down", client.ErrDown, false},
		{"timeout", client.ErrTimeout, false},
		{"nil", nil, false},
	} {
		if got := client.Refused(c.err); got != c.want {
			t.Errorf("%s: Refused = %v, want %v", c.name, got, c.want)
		}
	}
}

// Missed is wispd not answering: down, slow, or of another build's API.
func TestMissedIsWispdNotAnswering(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"down", client.ErrDown, true},
		{"timeout", fmt.Errorf("x: %w", client.ErrTimeout), true},
		{"skew", &client.SkewError{ClientBuild: "a", DaemonBuild: "b"}, true},
		{"a refusal", &wire.Error{Code: string(errs.NotFound), Message: "m"}, false},
		{"nil", nil, false},
	} {
		if got := client.Missed(c.err); got != c.want {
			t.Errorf("%s: Missed = %v, want %v", c.name, got, c.want)
		}
	}
}
