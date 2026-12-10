// Package launchdtest provides a fake launchctl for tests.
package launchdtest

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"wisp/lib/gateway/launchd"
)

// Fake is a /bin/sh launchctl first on PATH. It records each call's arguments
// and answers each verb from files the test sets.
type Fake struct {
	t   testing.TB
	dir string
}

const script = `#!/bin/sh
d="$(dirname "$0")/../state"
n=$(ls "$d/calls" | wc -l | tr -d ' ')
n=$((n + 1))
for a in "$@"; do printf '%s\n' "$a"; done > "$d/calls/$(printf '%06d' "$n")"
if [ -f "$d/answers/$1.out" ]; then cat "$d/answers/$1.out"; fi
if [ -f "$d/answers/$1.exit" ]; then exit "$(cat "$d/answers/$1.exit")"; fi
exit 0
`

// NewFake writes the fake into t.TempDir()/bin and puts it first on PATH.
func NewFake(t testing.TB) *Fake {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"bin", "state/calls", "state/answers"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "launchctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	return &Fake{t: t, dir: filepath.Join(root, "state")}
}

// Calls returns each recorded call's arguments, in order.
func (f *Fake) Calls() []launchd.Command {
	f.t.Helper()
	files, err := filepath.Glob(filepath.Join(f.dir, "calls", "*"))
	if err != nil {
		f.t.Fatal(err)
	}
	sort.Strings(files)
	var calls []launchd.Command
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			f.t.Fatal(err)
		}
		calls = append(calls, launchd.Command(strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")))
	}
	return calls
}

// Answer sets what the verb prints and the status it exits with.
func (f *Fake) Answer(verb, out string, exit int) {
	f.t.Helper()
	base := filepath.Join(f.dir, "answers", verb)
	if err := os.WriteFile(base+".out", []byte(out), 0o644); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(base+".exit", []byte(strconv.Itoa(exit)), 0o644); err != nil {
		f.t.Fatal(err)
	}
}
