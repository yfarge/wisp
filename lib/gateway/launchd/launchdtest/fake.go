// Package launchdtest provides a fake launchctl for tests.
package launchdtest

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"wisp/lib/gateway/launchd"
)

// Fake is a /bin/sh launchctl first on PATH. It records each call's arguments,
// whole: a call is listed only once all of them are written. It answers each verb from files the test sets: the verb's queued answers
// first, one per call, then its standing answer. A verb the test holds waits,
// once recorded, until the test lets it go.
type Fake struct {
	t      testing.TB
	dir    string
	queued int
}

const script = `#!/bin/sh
d="$(dirname "$0")/../state"
n=$(ls "$d/calls" | wc -l | tr -d ' ')
n=$((n + 1))
f="$d/calls/$(printf '%06d' "$n")"
for a in "$@"; do printf '%s\n' "$a"; done > "$d/call.$$"
mv "$d/call.$$" "$f"
while [ -n "$1" ] && [ -e "$d/hold/$1" ]; do sleep 0.01; done
a="$d/answers/$1"
q=""
if [ -n "$1" ] && [ -d "$d/queue/$1" ]; then q=$(ls "$d/queue/$1" | head -n 1); fi
if [ -n "$q" ]; then a="$d/queue/$1/${q%.*}"; fi
code=0
if [ -f "$a.out" ]; then cat "$a.out"; fi
if [ -f "$a.exit" ]; then code=$(cat "$a.exit"); fi
if [ -n "$q" ]; then rm -f "$a.out" "$a.exit"; fi
exit "$code"
`

// NewFake writes the fake into t.TempDir()/bin and puts it first on PATH.
func NewFake(t testing.TB) *Fake {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"bin", "state/calls", "state/answers", "state/queue", "state/hold"} {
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

// Kicked is how many times kickstart ran, with -k or without.
func (f *Fake) Kicked() int {
	f.t.Helper()
	n := 0
	for _, c := range f.Calls() {
		if len(c) > 0 && c[0] == "kickstart" {
			n++
		}
	}
	return n
}

// WaitCalls waits until n calls are recorded, as a launchctl started without
// waiting records its call a moment later. It fails the test after 10 s.
func (f *Fake) WaitCalls(n int) {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for len(f.Calls()) < n {
		if time.Now().After(deadline) {
			f.t.Fatalf("launchctl was called %d times in 10 s, want %d: %v", len(f.Calls()), n, f.Calls())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Hold makes the verb's calls wait, once recorded, until release is called
// or the test ends.
func (f *Fake) Hold(verb string) (release func()) {
	f.t.Helper()
	p := filepath.Join(f.dir, "hold", verb)
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		f.t.Fatal(err)
	}
	release = func() { _ = os.Remove(p) }
	f.t.Cleanup(release)
	return release
}

// Answer sets what the verb prints and the status it exits with, for every
// call that finds no queued answer.
func (f *Fake) Answer(verb, out string, exit int) {
	f.t.Helper()
	f.write(filepath.Join(f.dir, "answers", verb), out, exit)
}

// Queue adds a one-time answer for the verb. Its calls take the queued
// answers in the order they were queued, then the answer Answer set.
func (f *Fake) Queue(verb, out string, exit int) {
	f.t.Helper()
	dir := filepath.Join(f.dir, "queue", verb)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	f.queued++
	f.write(filepath.Join(dir, fmt.Sprintf("%06d", f.queued)), out, exit)
}

func (f *Fake) write(base, out string, exit int) {
	f.t.Helper()
	if err := os.WriteFile(base+".out", []byte(out), 0o644); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(base+".exit", []byte(strconv.Itoa(exit)), 0o644); err != nil {
		f.t.Fatal(err)
	}
}
