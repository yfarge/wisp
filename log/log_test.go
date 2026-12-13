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

func TestVerboseIsInits(t *testing.T) {
	defer Init(false)
	Init(true)
	if !Verbose() {
		t.Error("Verbose() = false after Init(true)")
	}
	Init(false)
	if Verbose() {
		t.Error("Verbose() = true after Init(false)")
	}
}
