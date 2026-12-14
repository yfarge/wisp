// Package stdio carries, in a context, what a workflow run's programs and
// lines get in place of the process's own: the environment its programs
// start with, and the writers its output goes to. wispd runs many runs in
// one process, so each run's caller's environment and its watchers'
// stdout and stderr travel with the run's context. In a CLI process
// nothing is set, and each is the process's own.
package stdio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type envKey struct{}

type outputKey struct{}

type output struct{ stdout, stderr io.Writer }

// WithEnv is ctx with env as the environment its programs start with. An
// empty env is one with no variables; nil sets none.
func WithEnv(ctx context.Context, env []string) context.Context {
	if env == nil {
		return ctx
	}
	return context.WithValue(ctx, envKey{}, env)
}

// Env is the environment ctx's programs start with: what WithEnv set,
// else this process's. It is a copy, the caller's to change.
func Env(ctx context.Context) []string {
	if env, ok := ctx.Value(envKey{}).([]string); ok {
		return slices.Clone(env)
	}
	return os.Environ()
}

// Getenv is the value of the variable name in Env(ctx), "" for none. The
// last one wins, as exec's.
func Getenv(ctx context.Context, name string) string {
	value := ""
	for _, pair := range Env(ctx) {
		if k, v, ok := strings.Cut(pair, "="); ok && k == name {
			value = v
		}
	}
	return value
}

// WithOutput is ctx with stdout and stderr as where its programs and lines
// write.
func WithOutput(ctx context.Context, stdout, stderr io.Writer) context.Context {
	return context.WithValue(ctx, outputKey{}, output{stdout, stderr})
}

// Stdout is where ctx's output goes: what WithOutput set, else os.Stdout.
func Stdout(ctx context.Context) io.Writer {
	if o, ok := ctx.Value(outputKey{}).(output); ok {
		return o.stdout
	}
	return os.Stdout
}

// Stderr is where ctx's messages go: what WithOutput set, else os.Stderr.
func Stderr(ctx context.Context) io.Writer {
	if o, ok := ctx.Value(outputKey{}).(output); ok {
		return o.stderr
	}
	return os.Stderr
}

// LookPath is the path of the program file on the PATH of Env(ctx), as a
// shell with that environment finds it, for a gateway to run it with that
// environment. A file with a slash is taken as it is. A relative PATH
// entry ("", ".", "bin") is skipped: it would name a folder relative to
// this process's, not the caller's (exec.LookPath refuses one too).
func LookPath(ctx context.Context, file string) (string, error) {
	if strings.Contains(file, "/") {
		if executable(file) {
			return file, nil
		}
		return "", fmt.Errorf("exec: %q: %w", file, ErrNotFound)
	}
	for _, dir := range filepath.SplitList(Getenv(ctx, "PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		if p := filepath.Join(dir, file); executable(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("exec: %q: %w", file, ErrNotFound)
}

// ErrNotFound is LookPath's error, wrapped, when no folder of the PATH
// holds the program.
var ErrNotFound = errors.New("executable file not found in $PATH")

// executable reports whether path is a file someone may run.
func executable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}
