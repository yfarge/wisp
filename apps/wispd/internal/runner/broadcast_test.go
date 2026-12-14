package runner

import (
	"context"
	"fmt"
	"io"
	"testing"

	"wisp/lib/wire"
)

// lines reads a watch of b to its close, each update's line.
func linesOf(t *testing.T, b *broadcast) []string {
	t.Helper()
	var out []string
	for u := range b.watch(context.Background()) {
		out = append(out, u.Stream+": "+u.Line)
	}
	return out
}

// A \r ends a line as a \n does, so a progress line reaches the watchers
// as it is drawn; \r\n is one end, even split across writes.
func TestACarriageReturnEndsALine(t *testing.T) {
	b := newBroadcast()
	w := b.writer(wire.StreamErr)
	for _, chunk := range []string{"Updating files:  50%\r", "Updating files: 100%\r", "\n", "done\r\n", "left"} {
		_, _ = io.WriteString(w, chunk)
	}
	b.mu.Lock()
	n := len(b.updates)
	b.mu.Unlock()
	if n != 3 {
		t.Errorf("before the close, %d lines reached the watchers, want 3", n)
	}
	b.close()
	got := fmt.Sprint(linesOf(t, b))
	if want := fmt.Sprint([]string{"err: Updating files:  50%", "err: Updating files: 100%", "err: done", "err: left"}); got != want {
		t.Errorf("lines = %s, want %s", got, want)
	}
}

// An execution keeps its last maxKept updates: a watcher that comes late
// gets those; one that falls behind skips what went.
func TestTheHistoryKeptIsCapped(t *testing.T) {
	defer func(n int) { maxKept = n }(maxKept)
	maxKept = 10
	b := newBroadcast()
	w := b.writer(wire.StreamOut)
	for i := range 25 {
		fmt.Fprintf(w, "line %d\n", i)
	}
	b.close()
	got := linesOf(t, b)
	if len(got) != 10 || got[0] != "out: line 15" || got[9] != "out: line 24" {
		t.Errorf("a late watcher got %q, want lines 15 to 24", got)
	}
}

// A line that ended at a \r alone says so (Redraw), so a watcher draws
// the next over it, as a terminal would; one that ended at \r\n doesn't.
// A line still waiting for what follows its \r goes, redrawn, at the
// close.
func TestALineSaysItIsRedrawn(t *testing.T) {
	b := newBroadcast()
	w := b.writer(wire.StreamErr)
	for _, chunk := range []string{"50%\r", "100%\r", "\n", "done\r\n", "next\r"} {
		_, _ = io.WriteString(w, chunk)
	}
	b.close()
	var got []string
	for u := range b.watch(context.Background()) {
		got = append(got, fmt.Sprintf("%s %v", u.Line, u.Redraw))
	}
	if want := fmt.Sprint([]string{"50% true", "100% false", "done false", "next true"}); fmt.Sprint(got) != want {
		t.Errorf("lines = %v, want %s", got, want)
	}
}
