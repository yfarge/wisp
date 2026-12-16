package command

import "testing"

func TestVerboseIsSetVerboses(t *testing.T) {
	defer SetVerbose(false)
	SetVerbose(true)
	if !Verbose() {
		t.Error("Verbose() = false after SetVerbose(true)")
	}
	SetVerbose(false)
	if Verbose() {
		t.Error("Verbose() = true after SetVerbose(false)")
	}
}
