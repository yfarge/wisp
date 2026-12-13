package log

import (
	"log/slog"
	"os"
)

var logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
	Level: slog.LevelInfo,
}))

// verbose is Init's: whether -v was given.
var verbose bool

// Init sets the logger's level: debug with -v (verbose), else info.
func Init(v bool) {
	verbose = v
	level := slog.LevelInfo
	if v {
		level = slog.LevelDebug
	}
	logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: level,
	}))
}

func Debug(msg string, args ...any) { logger.Debug(msg, args...) }
func Info(msg string, args ...any)  { logger.Info(msg, args...) }
func Warn(msg string, args ...any)  { logger.Warn(msg, args...) }
func Error(msg string, args ...any) { logger.Error(msg, args...) }

// Verbose reports whether -v was given (Init's verbose): a command sends
// it with a run, which then says each activity it begins.
func Verbose() bool { return verbose }
