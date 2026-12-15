// Package taskwatch is wispd's task watch hub: it reads every task's row
// again when poked, and sends each watcher what changed.
//
// Run's goroutine owns the rows, the seq and the timers. Poke asks for a
// read: Delay (100 ms) after the first poke since the last read began,
// and at least Gap (250 ms) after that read began, so a burst of pokes is
// one read. Pokes meanwhile join it, and a poke during a read asks for
// one more after it. One read runs at a time. While anyone watches, a
// timer reads every Every (2 s), for what raises no poke; with nobody
// watching, the hub reads nothing.
//
// Watch's first frame is a snapshot from a read begun after Watch was
// called, without Delay; then a change after each read that differs (diff
// compares each row's JSON by id, and the order, the config's error and
// the read's error). Every frame carries the epoch; seq counts the change
// frames of the epoch across watchers, and a snapshot's is the last change
// it includes. A failed read keeps the rows and sets Error; the next read
// that succeeds clears it. The hub keeps the last good rows for as long
// as it lives, so a watcher whose snapshot comes from a failed read gets
// them with the error. The hub logs a failed read once while its error
// lasts (`watch: reading the tasks: <err>`), and a read over 500 ms at
// most once a minute (`watch: reading the tasks took <d>`).
//
// Each watcher has a queue of Queue (64) frames, and the hub never waits
// on one: when its queue is full, the hub drops the queue for a start-over
// frame ("fell behind") and closes its channel. Stop gives each watcher a
// stopping frame and closes its channel, and returns once every frame is
// queued; a later Watch gets only that frame. When Run's ctx ends without
// a Stop, Run sends the stopping frames itself ("wispd stopped"), then
// returns once its read in flight has returned, sending and logging
// nothing of that read; a Stop after that does nothing. Run waits for
// that read StopWait (2 s) at most, as a hung tmux can hold it for good:
// then it logs `watch: the read in flight didn't return within 2s;
// stopping without it`, returns, and drops the read's result. Closing a
// watcher's channel never drops a frame already queued in it, except when
// it fell behind. A watcher whose ctx ends leaves: its channel closes and
// the others go on. The hub sends no heartbeat: GET /v1/watch
// (internal/api) writes one after 15 s with no frame.
package taskwatch
