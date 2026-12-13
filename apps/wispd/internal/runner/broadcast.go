package runner

import (
	"bytes"
	"context"
	"io"
	"sync"

	"wisp/lib/wire"
)

// maxKept is how many of an execution's updates its broadcast keeps: a
// watcher that comes late gets the last maxKept, and one that falls that
// far behind skips what went. A test lowers it.
var maxKept = 10000

// broadcast is one execution's updates, its last maxKept kept from the
// execution's start, for every watcher: one who comes late is given
// those, then each new one. It never holds the run up: each watcher reads
// at its own pace.
type broadcast struct {
	mu      sync.Mutex
	updates []wire.RunUpdate
	dropped int // updates before updates[0], gone
	closed  bool
	changed chan struct{}            // closed, and replaced, at each change
	partial map[string]*bytes.Buffer // a stream's line not yet ended
	cr      map[string]bool          // the stream's line ended at a \r, not yet sent
}

func newBroadcast() *broadcast {
	return &broadcast{changed: make(chan struct{}), partial: map[string]*bytes.Buffer{}, cr: map[string]bool{}}
}

// add sends u to every watcher. After close it is dropped.
func (b *broadcast) add(u wire.RunUpdate) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.addLocked(u)
}

func (b *broadcast) addLocked(u wire.RunUpdate) {
	if b.closed {
		return
	}
	b.updates = append(b.updates, u)
	if over := len(b.updates) - maxKept; over > 0 {
		b.updates = append(b.updates[:0:0], b.updates[over:]...)
		b.dropped += over
	}
	close(b.changed)
	b.changed = make(chan struct{})
}

// close ends the broadcast: a line not yet ended goes as it is, one that
// ended at a \r redrawn, and each watcher's stream closes once it has
// read every update.
func (b *broadcast) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, stream := range []string{wire.StreamOut, wire.StreamErr} {
		if p := b.partial[stream]; p != nil && (p.Len() > 0 || b.cr[stream]) {
			b.addLocked(wire.RunUpdate{Line: p.String(), Stream: stream, Redraw: b.cr[stream]})
			p.Reset()
			b.cr[stream] = false
		}
	}
	if b.closed {
		return
	}
	b.closed = true
	close(b.changed)
}

// writer is stream's writer: each line written to it, without its end, is
// an update of that stream. A line ends at a \n, at a \r\n, or at a \r
// alone, so a progress line a program redraws reaches the watchers each
// time, marked Redraw. A line ended at a \r goes once the next byte
// shows whether a \n follows: a redrawn line reaches the watchers when
// the next is begun. A line may come in pieces.
func (b *broadcast) writer(stream string) io.Writer { return lineWriter{b, stream} }

type lineWriter struct {
	b      *broadcast
	stream string
}

func (w lineWriter) Write(p []byte) (int, error) {
	b := w.b
	b.mu.Lock()
	defer b.mu.Unlock()
	buf := b.partial[w.stream]
	if buf == nil {
		buf = &bytes.Buffer{}
		b.partial[w.stream] = buf
	}
	for _, c := range p {
		if b.cr[w.stream] {
			// The line ended at a \r: a \n after it ends it as one line,
			// anything else begins the line drawn over it.
			b.cr[w.stream] = false
			b.addLocked(wire.RunUpdate{Line: buf.String(), Stream: w.stream, Redraw: c != '\n'})
			buf.Reset()
			if c == '\n' {
				continue
			}
		}
		switch c {
		case '\r':
			b.cr[w.stream] = true
		case '\n':
			b.addLocked(wire.RunUpdate{Line: buf.String(), Stream: w.stream})
			buf.Reset()
		default:
			buf.WriteByte(c)
		}
	}
	return len(p), nil
}

// watch is a channel of every update kept, then each new one as it comes.
// It closes once the broadcast has closed and it has given every update,
// or when ctx ends.
func (b *broadcast) watch(ctx context.Context) <-chan wire.RunUpdate {
	out := make(chan wire.RunUpdate)
	go func() {
		defer close(out)
		next := 0 // counting the dropped ones too
		for {
			b.mu.Lock()
			from := max(next-b.dropped, 0)
			pending := b.updates[from:]
			closed, changed := b.closed, b.changed
			next = b.dropped + len(b.updates)
			b.mu.Unlock()
			for _, u := range pending {
				select {
				case out <- u:
				case <-ctx.Done():
					return
				}
			}
			if closed {
				return
			}
			select {
			case <-changed:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}
