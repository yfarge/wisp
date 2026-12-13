// Package channel owns notification.requested and the delivery channels.
// Request records the event, keyed by the note's pane, in the caller's
// transaction; each channel consumes it (desktop's in wispd) and NoteOf
// reads the note back.
package channel
