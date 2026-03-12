package log

import "testing"

func TestInitDoesNotPanic(t *testing.T) {
	Init(false)
	Debug("test debug")
	Info("test info")
}

func TestInitVerboseDoesNotPanic(t *testing.T) {
	Init(true)
	Debug("test debug verbose")
}
