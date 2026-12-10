package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// Package is the part of `go list -json` output that deplint needs.
type Package struct {
	ImportPath   string
	Imports      []string
	TestImports  []string // imports of the package's _test.go files
	XTestImports []string // imports of its external (package x_test) test files
}

// listEnv is added to the environment of `go list`, so platform-specific files
// for macOS are always seen, whatever the host is.
var listEnv = []string{"GOOS=darwin"}

// loadPackages lists every package in the current module, with its test
// imports.
func loadPackages() ([]Package, error) {
	cmd := exec.Command("go", "list", "-json", "./...")
	cmd.Env = append(os.Environ(), listEnv...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w\n%s", err, stderr.String())
	}
	var pkgs []Package
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p Package
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("decode go list output: %w", err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}
