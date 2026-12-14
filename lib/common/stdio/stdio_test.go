package stdio

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWithNothingSetItIsTheProcesss(t *testing.T) {
	ctx := context.Background()
	if got := Env(ctx); !reflect.DeepEqual(got, os.Environ()) {
		t.Errorf("Env = %d variables, want this process's %d", len(got), len(os.Environ()))
	}
	if Stdout(ctx) != os.Stdout || Stderr(ctx) != os.Stderr {
		t.Errorf("Stdout, Stderr aren't this process's")
	}
}

func TestARunsEnvironmentAndWriters(t *testing.T) {
	var out, errOut bytes.Buffer
	env := []string{"PATH=/run/bin", "X_FROM_SHELL=1"}
	ctx := WithOutput(WithEnv(context.Background(), env), &out, &errOut)
	if got := Env(ctx); !reflect.DeepEqual(got, env) {
		t.Errorf("Env = %v, want %v", got, env)
	}
	if Stdout(ctx) != &out || Stderr(ctx) != &errOut {
		t.Errorf("Stdout, Stderr aren't the ones set")
	}
	// An empty environment is one, not this process's.
	if got := Env(WithEnv(context.Background(), []string{})); len(got) != 0 {
		t.Errorf("Env of an empty environment = %v, want none", got)
	}
}

func TestGetenvReadsTheEnvironmentInCtx(t *testing.T) {
	ctx := WithEnv(context.Background(), []string{"A=1", "B=2", "A=3"})
	if got := Getenv(ctx, "A"); got != "3" { // the last one wins, as exec's
		t.Errorf("Getenv(A) = %q, want 3", got)
	}
	if got := Getenv(ctx, "C"); got != "" {
		t.Errorf("Getenv(C) = %q, want none", got)
	}
}

// A program is found on the run's PATH, not this process's.
func TestLookPathSearchesTheRunsPath(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "only-here")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "not-runnable"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := WithEnv(context.Background(), []string{"PATH=/nowhere" + string(os.PathListSeparator) + dir})
	if got, err := LookPath(ctx, "only-here"); err != nil || got != prog {
		t.Errorf("LookPath = %q, %v; want %s", got, err, prog)
	}
	if _, err := LookPath(ctx, "not-runnable"); err == nil {
		t.Error("LookPath found a file that isn't executable")
	}
	if _, err := LookPath(ctx, "sh"); err == nil {
		t.Error("LookPath found sh, which isn't on the run's PATH")
	}
	if got, err := LookPath(ctx, prog); err != nil || got != prog {
		t.Errorf("LookPath of a path = %q, %v; want it as it is", got, err)
	}
}

// Env is a copy: appending to it, as a gateway does, never writes into
// the run's environment.
func TestEnvIsACopy(t *testing.T) {
	env := make([]string, 1, 4) // room to append in place
	env[0] = "A=1"
	ctx := WithEnv(context.Background(), env)
	_ = append(Env(ctx), "B=2")
	if got := Env(ctx); len(got) != 1 || env[:2][1] == "B=2" {
		t.Errorf("an append to Env wrote into the run's environment: %q", env[:2])
	}
}

// A relative PATH entry ("", ".", "bin") would find a program relative to
// wispd's folder, not the caller's: LookPath skips it, as exec.LookPath
// refuses it.
func TestLookPathSkipsRelativeEntries(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for _, path := range []string{"", ".", ":" + "/nowhere", "./"} {
		ctx := WithEnv(context.Background(), []string{"PATH=" + path})
		if got, err := LookPath(ctx, "tool"); err == nil {
			t.Errorf("PATH=%q: LookPath = %q, want not found", path, got)
		}
	}
}
