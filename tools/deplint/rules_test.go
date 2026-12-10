package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRulesUnknownKeyFails(t *testing.T) {
	file := filepath.Join(t.TempDir(), rulesFile)
	if err := os.WriteFile(file, []byte("alow:\n  a: [b]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := loadRules(file)
	if err == nil || !strings.Contains(err.Error(), file) || !strings.Contains(err.Error(), "alow") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadAllRulesReadsLibDomains(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, rulesFile, "allow:\n  domain-x: ['-']\n")
	writeFile(t, dir, "lib/domain-x/"+rulesFile, "allow:\n  a: [b]\n")
	writeFile(t, dir, "lib/domain-y/README.md", "no rules file here\n")
	writeFile(t, dir, "lib/gateway/"+rulesFile, "allow:\n  a: [b]\n")
	_, domains, err := loadAllRules(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(domains) != 1 || !domains["domain-x"].allows("a", "b") {
		t.Fatalf("domains = %+v, want only domain-x", domains)
	}
}

func TestLoadAllRulesWithoutLib(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, rulesFile, "allow:\n  a: ['-']\n")
	_, domains, err := loadAllRules(dir)
	if err != nil || len(domains) != 0 {
		t.Fatalf("domains = %+v, err = %v", domains, err)
	}
}
