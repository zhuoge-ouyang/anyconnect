package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigAtomicReplaceAndFailedPublish(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeConfigAtomic(path, []byte("complete replacement")); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "complete replacement" {
		t.Fatalf("replacement: %q %v", data, err)
	}
	// A directory at the destination makes publish fail after staging succeeds.
	blocked := filepath.Join(dir, "blocked")
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(blocked, "keep")
	if err := os.WriteFile(marker, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeConfigAtomic(blocked, []byte("new")); err == nil {
		t.Fatal("expected publish error")
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "keep" {
		t.Fatal("failed publish changed previous destination")
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".config-*.tmp"))
	if len(left) != 0 {
		t.Fatal("staged files left behind")
	}
}
