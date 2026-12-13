package runner

import (
	"bytes"
	"context"
	"io"
	"sync"

	"wisp/lib/wire"
)

// broadcast is one execution's updates, kept from the execution's start,
// for every watcher: one who comes late is given them all, then each new
// one. It never holds the run up: each watcher reads at its own pace.
type broadcast struct {
	mu      sync.Mutex
	updates []wire.RunUpdate
	closed  bool
	changed chan struct{}            // closed, and replaced, at each change
	partial map[string]*bytes.Buffer // a stream's line not yet ended
}

func newBroadcast() *broadcast {
	return &broadcast{changed: make(chan struct{}), partial: map[string]*bytes.Buffer{}}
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
	close(b.changed)
	b.changed = make(chan struct{})
}

// close ends the broadcast: a line not yet ended goes as it is, and each
// watcher's stream closes once it has read every update.
func (b *broadcast) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, stream := range []string{wire.StreamOut, wire.StreamErr} {
		if p := b.partial[stream]; p != nil && p.Len() > 0 {
			b.addLocked(wire.RunUpdate{Line: p.String(), Stream: stream})
			p.Reset()
		}
	}
	if b.closed {
		return
	}
	b.closed = true
	close(b.changed)
}

// writer is stream's writer: each line written to it, without its
// newline, is an update of that stream. A line may come in pieces.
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
	buf.Write(p)
	for {
		i := bytes.IndexByte(buf.Bytes(), '\n')
		if i < 0 {
			return len(p), nil
		}
		line := string(buf.Next(i + 1)[:i])
		b.addLocked(wire.RunUpdate{Line: line, Stream: w.stream})
	}
}

// watch is a channel of every update from the first, then each new one
// as it comes. It closes once the broadcast has closed and it has given
// every update, or when ctx ends.
func (b *broadcast) watch(ctx context.Context) <-chan wire.RunUpdate {
	out := make(chan wire.RunUpdate)
	go func() {
		defer close(out)
		next := 0
		for {
			b.mu.Lock()
			pending, closed, changed := b.updates[next:], b.closed, b.changed
			next = len(b.updates)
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
