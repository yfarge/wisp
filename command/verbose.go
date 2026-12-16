package command

// verbose is SetVerbose's: whether -v was given.
var verbose bool

// SetVerbose records whether -v was given; main calls it once, before it
// runs a command.
func SetVerbose(v bool) { verbose = v }

// Verbose reports whether -v was given (SetVerbose's): a command sends
// it with a run, which then says each activity it begins.
func Verbose() bool { return verbose }
