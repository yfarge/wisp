package qid

import (
	"fmt"
	"time"
)

// Entity names a kind of qid.
type Entity interface{ Name() string }

type Task struct{}
type Worktree struct{}
type Pane struct{}
type Agent struct{}

func (Task) Name() string     { return "task" }
func (Worktree) Name() string { return "worktree" }
func (Pane) Name() string     { return "pane" }
func (Agent) Name() string    { return "agent" }

// Of is a qid of entity E.
type Of[E Entity] string

func entityName[E Entity]() string {
	var e E
	return e.Name()
}

// NewOf returns a new qid of entity E: a UUIDv7 of now's millisecond and 74
// random bits. A time before 1970 or past the 48 bits, such as the zero
// time, uses the current time instead of wrapping.
func NewOf[E Entity](now time.Time) Of[E] {
	if ms := now.UnixMilli(); ms < 0 || ms > maxMillis {
		now = time.Now()
	}
	return Of[E](fmt.Sprintf("qid::%s:%s", entityName[E](), newUUIDv7(now, randomBytes())))
}

// ParseOf accepts a qid of entity E and refuses any other.
func ParseOf[E Entity](s string) (Of[E], error) {
	q, err := Parse(s)
	if err != nil || q.Entity() != entityName[E]() {
		return "", fmt.Errorf("not a %s id: %q", entityName[E](), s)
	}
	return Of[E](s), nil
}

func (id Of[E]) Qid() Qid { return Qid(id) }

func (id Of[E]) DisplayID() string { return Qid(id).DisplayID() }
