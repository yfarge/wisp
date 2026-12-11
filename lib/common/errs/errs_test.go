package errs

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
)

type refusal struct{}

func (refusal) Error() string { return "refused" }
func (refusal) ErrCode() Code { return RefusedForAgent }

var errX = New(NotFound, "x")

func TestNewKeepsTheTextAndWraps(t *testing.T) {
	if got := New(Conflict, "%s already exists", "x").Error(); got != "x already exists" {
		t.Errorf("Error() = %q, want %q", got, "x already exists")
	}
	err := New(Internal, "read: %w", io.EOF)
	if !errors.Is(err, io.EOF) {
		t.Errorf("errors.Is(%v, io.EOF) = false, want true", err)
	}
}

func TestCodeOfFindsTheFirstCode(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want Code
	}{
		{"nil", nil, ""},
		{"plain error", io.EOF, Internal},
		{"through fmt.Errorf", fmt.Errorf("a: %w", New(NotFound, "b")), NotFound},
		{"outer code wins", Wrap(Conflict, New(NotFound, "b")), Conflict},
		{"any Coded", refusal{}, RefusedForAgent},
	}
	for _, c := range cases {
		if got := CodeOf(c.err); got != c.want {
			t.Errorf("%s: CodeOf = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestWrapOfNilIsNil(t *testing.T) {
	if err := Wrap(Conflict, nil); err != nil {
		t.Errorf("Wrap(Conflict, nil) = %v, want nil", err)
	}
}

func TestUsageTextAndQuiet(t *testing.T) {
	u := UsageText("usage: wisp x")
	if !u.Plain || u.Code != Usage || u.Error() != "usage: wisp x" {
		t.Errorf("UsageText = %+v, want Plain Usage with its text", u)
	}
	q := Quiet(Internal)
	if !q.Quiet || q.Code != Internal || q.Error() != "internal" {
		t.Errorf("Quiet(Internal) = %+v (%q), want Quiet, Error() internal", q, q.Error())
	}
}

func TestSentinelsStillMatch(t *testing.T) {
	err := fmt.Errorf("lookup: %w", errX)
	if !errors.Is(err, errX) {
		t.Errorf("errors.Is(%v, errX) = false, want true", err)
	}
}

func TestCodesAreTheFive(t *testing.T) {
	want := []Code{"usage", "not_found", "refused_for_agent", "conflict", "internal"}
	if got := Codes(); !slices.Equal(got, want) {
		t.Errorf("Codes() = %v, want %v", got, want)
	}
}
