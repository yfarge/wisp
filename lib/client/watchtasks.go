package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"wisp/lib/wire"
)

var (
	// ErrStartOver ends a task watch that wispd told to start over (it
	// fell behind), whose frames came out of order, or one of whose
	// frames doesn't decode. The caller watches again, from a new
	// snapshot.
	ErrStartOver = fmt.Errorf("%w: the watch must start over", ErrUnavailable)
	// ErrSilent ends a task watch that heard no frame, not even a
	// heartbeat, for three wire.WatchHeartbeat.
	ErrSilent = fmt.Errorf("%w: the watch went silent", ErrUnavailable)
)

// watchHeartbeat is the heartbeat WatchTasks expects; tests lower it.
var watchHeartbeat = wire.WatchHeartbeat

// StoppingError is the end of a watch wispd said it stopped. It is
// ErrUnavailable: the caller watches again once wispd is back.
type StoppingError struct{ Why string }

// Error says wispd stopped, and why.
func (e *StoppingError) Error() string {
	return fmt.Sprintf("%v: wispd is stopping (%s)", ErrUnavailable, e.Why)
}

// Unwrap is ErrUnavailable.
func (e *StoppingError) Unwrap() error { return ErrUnavailable }

// TaskList is the watched tasks after a snapshot or a change.
type TaskList struct {
	Build  string      // the reply's Wisp-Build
	Epoch  string      // the snapshot's
	Seq    uint64      // the last change's, or the snapshot's
	Tasks  []wire.Task // in Assemble's order
	Config string      // why config.toml doesn't decode
	Error  string      // why wispd's last read failed
}

// WatchTasks is GET /v1/watch (Decision 15). It keeps the task list from
// the snapshot and each change after it, and calls each with the whole
// list, in order, after each; each may keep the list it gets, and must
// return promptly: the silence clock runs meanwhile. It has no
// budget: it waits as long as ctx does, and wispd's reply headers within
// CommandBudget, as Watch. A heartbeat only says the stream is alive, and
// one before the snapshot is fine.
//
// It returns when the stream ends: ErrCutShort when it ended with no
// stopping frame, a *StoppingError when wispd said it stops, ErrStartOver
// when wispd said to start over, a frame doesn't decode, or a frame came
// out of order (a first frame that isn't a snapshot, a change of another
// epoch, or whose seq isn't the last one plus one, or whose order names a
// task the list hasn't got), ErrSilent when no frame came for three
// heartbeats, ErrDown when wispd went away, a *SkewError for a 426, a
// refusal's *wire.Error, or ctx's error. Each but the last three is
// ErrUnavailable.
func (c *Client) WatchTasks(ctx context.Context, each func(TaskList)) error {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	resp, err := c.stream(sctx, wire.PathWatch, "watching the tasks")
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	silence := 3 * watchHeartbeat
	var silent atomic.Bool
	quiet := time.AfterFunc(silence, func() { silent.Store(true); cancel() })
	defer quiet.Stop()

	w := taskWatch{list: TaskList{Build: resp.Header.Get(wire.HeaderBuild)}}
	dec := json.NewDecoder(resp.Body)
	for {
		var f wire.WatchFrame
		if err := dec.Decode(&f); err != nil {
			switch {
			case ctx.Err() != nil:
				return ctx.Err()
			case silent.Load():
				return ErrSilent
			case errors.Is(err, io.EOF):
				return ErrCutShort
			case garbled(err):
				return fmt.Errorf("%w (a frame that doesn't decode: %v)", ErrStartOver, err)
			}
			return classify(err)
		}
		if !quiet.Stop() {
			return ErrSilent // it went silent as this frame came
		}
		quiet.Reset(silence)
		if err := w.take(f); err != nil {
			return err
		}
		if f.Snapshot != nil || f.Change != nil {
			each(w.copy())
		}
	}
}

// garbled reports whether a frame's bytes came but aren't a frame. A
// stream cut mid-frame is io.ErrUnexpectedEOF, which classify reads as
// ErrDown.
func garbled(err error) bool {
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	return errors.As(err, &syntax) || errors.As(err, &typ)
}

// taskWatch is the task list WatchTasks keeps: the rows by id, in order.
type taskWatch struct {
	list TaskList // its Tasks unused: order and rows hold them
	have bool     // a snapshot came
	rows map[string]wire.Task
	ids  []string
}

// take applies one frame to the list, or says how the watch ends.
func (w *taskWatch) take(f wire.WatchFrame) error {
	switch {
	case f.Stopping != "":
		return &StoppingError{Why: f.Stopping}
	case f.StartOver != "":
		return fmt.Errorf("%w (%s)", ErrStartOver, f.StartOver)
	case f.Snapshot != nil:
		if w.have {
			return fmt.Errorf("%w (a second snapshot)", ErrStartOver)
		}
		w.have = true
		w.list.Epoch, w.list.Seq = f.Epoch, f.Seq
		w.list.Config, w.list.Error = f.Snapshot.Config, f.Snapshot.Error
		w.rows = make(map[string]wire.Task, len(f.Snapshot.Tasks))
		w.ids = make([]string, 0, len(f.Snapshot.Tasks))
		for _, t := range f.Snapshot.Tasks {
			w.rows[t.ID] = t
			w.ids = append(w.ids, t.ID)
		}
	case f.Change != nil:
		return w.change(f)
	}
	return nil // a heartbeat
}

// change applies a change frame, which must follow the last frame.
func (w *taskWatch) change(f wire.WatchFrame) error {
	switch {
	case !w.have:
		return fmt.Errorf("%w (a change before the snapshot)", ErrStartOver)
	case f.Epoch != w.list.Epoch:
		return fmt.Errorf("%w (epoch %s, not %s)", ErrStartOver, f.Epoch, w.list.Epoch)
	case f.Seq != w.list.Seq+1:
		return fmt.Errorf("%w (seq %d after %d)", ErrStartOver, f.Seq, w.list.Seq)
	}
	ch := f.Change
	for _, t := range ch.Tasks {
		w.rows[t.ID] = t
	}
	for _, id := range ch.Gone {
		delete(w.rows, id)
	}
	rows := make(map[string]wire.Task, len(ch.Order))
	for _, id := range ch.Order {
		t, ok := w.rows[id]
		if !ok {
			return fmt.Errorf("%w (task %s is unknown)", ErrStartOver, id)
		}
		rows[id] = t
	}
	w.rows, w.ids = rows, ch.Order
	w.list.Seq = f.Seq
	if ch.Config != nil {
		w.list.Config = *ch.Config
	}
	if ch.Error != nil {
		w.list.Error = *ch.Error
	}
	return nil
}

// copy is the list as it stands, with tasks of its own.
func (w *taskWatch) copy() TaskList {
	l := w.list
	l.Tasks = make([]wire.Task, 0, len(w.ids))
	for _, id := range w.ids {
		l.Tasks = append(l.Tasks, w.rows[id])
	}
	return l
}
