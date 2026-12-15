// Package errs is wisp's typed errors: a failure with a code saying what
// kind it is. Code below the apps returns them rather than exiting; main.go,
// through apps/cli, turns them into an exit code and the text on stderr.
// Over the socket the code travels as wire.Error's. Line words an error
// as a line about a name, such as a task resume skips.
package errs

import (
	"errors"
	"fmt"
	"strings"
)

// Code says what kind of failure an error is.
type Code string

const (
	Usage           Code = "usage"
	NotFound        Code = "not_found"
	RefusedForAgent Code = "refused_for_agent"
	Conflict        Code = "conflict"
	Parked          Code = "parked" // a workflow run stopped where it can't go on by itself
	Internal        Code = "internal"
)

// Codes returns the six codes, in this order.
func Codes() []Code {
	return []Code{Usage, NotFound, RefusedForAgent, Conflict, Parked, Internal}
}

// Coded is an error that names its code. *Error is one; so is policy's
// *Refusal.
type Coded interface {
	error
	ErrCode() Code
}

// Error is a failure with a code.
type Error struct {
	Code  Code
	Err   error // what went wrong; its text is the message. nil only when Quiet
	Plain bool  // a usage text: printed as it is, without "wisp: "
	Quiet bool  // the command already said why: nothing more is printed
}

// Error returns Err's text, or the code's name when Err is nil.
func (e *Error) Error() string {
	if e.Err == nil {
		return string(e.Code)
	}
	return e.Err.Error()
}

// Unwrap returns Err, so errors.Is and errors.As see through an Error.
func (e *Error) Unwrap() error { return e.Err }

// ErrCode returns e's code; it makes *Error a Coded.
func (e *Error) ErrCode() Code { return e.Code }

// New returns an Error whose Err is fmt.Errorf(format, args...), so %w works.
func New(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Err: fmt.Errorf(format, args...)}
}

// UsageText returns a Usage error that prints text as it is.
func UsageText(text string) *Error {
	return &Error{Code: Usage, Err: errors.New(text), Plain: true}
}

// Quiet returns an error that prints nothing: the command already said why.
func Quiet(code Code) *Error {
	return &Error{Code: code, Quiet: true}
}

// CodeOf is the code of the first Coded error in err's chain: "" for nil,
// Internal when none has one.
func CodeOf(err error) Code {
	if err == nil {
		return ""
	}
	var c Coded
	if errors.As(err, &c) {
		return c.ErrCode()
	}
	return Internal
}

// Line is err as a line about name: err's text when it already starts
// with name and a space, as a busy, parked or conflict error about a task
// does, and "name: " before it otherwise.
func Line(name string, err error) string {
	if strings.HasPrefix(err.Error(), name+" ") {
		return err.Error()
	}
	return name + ": " + err.Error()
}
