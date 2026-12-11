// Package channel owns delivery channels. Request is notification.requested:
// today it delivers to each channel in turn, and in stage 7 it writes the
// event and each channel consumes it.
package channel
