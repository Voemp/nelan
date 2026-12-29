package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRefuseDifferentArchiveBeforeExtraction(t *testing.T) {
	input := filepath.Join(t.TempDir(), "input.zip")
	if err := os.WriteFile(input, []byte("a different build"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := extract(input, dest); err == nil || !strings.Contains(err.Error(), "unverified") {
		t.Fatalf("expected digest mismatch, got %v", err)
	}
	if files, err := os.ReadDir(dest); err != nil || len(files) != 0 {
		t.Fatalf("destination changed: %v, %v", files, err)
	}
}
