package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	rulesFile = ".deplint.rules.yml"
	// libDir is the folder that holds the shared packages: the domain-*
	// units, gateway, common, wire and client.
	libDir = "lib"
)

// domainDir is the folder of a domain-* unit, relative to the repo root.
func domainDir(unit string) string { return path.Join(libDir, unit) }

// domainRulesFile is the rules file of a domain-* unit, relative to the repo root.
func domainRulesFile(unit string) string { return path.Join(domainDir(unit), rulesFile) }

// Rules is the content of one .deplint.rules.yml file. Allow maps a unit (or a
// glob of units) to the units it may import; "-" means none. Exec lists the
// units allowed to import os/exec and only appears in the root file.
type Rules struct {
	Allow map[string][]string `yaml:"allow"`
	Exec  []string            `yaml:"exec"`
}

// matches reports whether pattern, an exact name or a path.Match glob, matches name.
func matches(pattern, name string) bool {
	ok, err := path.Match(pattern, name)
	return err == nil && ok
}

// allowedFor returns the union of the allow lists of every key matching unit,
// and whether any key matched.
func (r Rules) allowedFor(unit string) (list []string, found bool) {
	for key, entries := range r.Allow {
		if matches(key, unit) {
			found = true
			list = append(list, entries...)
		}
	}
	return list, found
}

// allows reports whether from may import to.
func (r Rules) allows(from, to string) bool {
	list, _ := r.allowedFor(from)
	for _, entry := range list {
		if entry != "-" && matches(entry, to) {
			return true
		}
	}
	return false
}

func loadRules(file string) (Rules, error) {
	var r Rules
	data, err := os.ReadFile(file)
	if err != nil {
		return r, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&r); err != nil && !errors.Is(err, io.EOF) {
		return r, fmt.Errorf("%s: %w", file, err)
	}
	return r, nil
}

// loadAllRules reads the root rules file and the rules file of every
// lib/domain-* directory that has one. The domain rules are keyed by unit
// name, for example "domain-task".
func loadAllRules(dir string) (Rules, map[string]Rules, error) {
	root, err := loadRules(filepath.Join(dir, rulesFile))
	if err != nil {
		return root, nil, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, libDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return root, nil, err
	}
	domains := map[string]Rules{}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "domain-") {
			continue
		}
		file := filepath.Join(dir, filepath.FromSlash(domainRulesFile(e.Name())))
		if _, err := os.Stat(file); err != nil {
			continue
		}
		r, err := loadRules(file)
		if err != nil {
			return root, nil, err
		}
		domains[e.Name()] = r
	}
	return root, domains, nil
}
