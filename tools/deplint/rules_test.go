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
