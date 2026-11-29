package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseConfigRecognizesCorruptYAML(t *testing.T) {
	_, _, err := parseConfig("config.yaml", []byte("vpn_sites: [\n  - name: x\n bad"))
	if !errors.Is(err, ErrConfigCorrupt) {
		t.Fatalf("parseConfig error = %v, want ErrConfigCorrupt", err)
	}
	cfg, _, err := parseConfig("config.yaml", []byte("split_mode: domestic_direct\n"))
	if err != nil || cfg == nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestBackupCorruptConfigPreservesContentAndSurvivesSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := []byte("vpn_sites:\n  - name: 我的节点\n    server: https://example.invalid\n  bad: [\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 6, 20, 1, 2, 0, time.Local)
	backup, err := BackupCorruptConfig(path, now)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(backup) != "config.yaml.corrupt-20261106-200102" {
		t.Fatalf("backup name = %s", filepath.Base(backup))
	}
	// 之后的保存覆盖原路径，备份不能受影响。
	if err := writeConfigAtomic(path, []byte("defaults")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(backup)
	if err != nil || string(got) != string(original) {
		t.Fatalf("backup content = %q, %v", got, err)
	}
	// 同一秒内再次备份不能覆盖第一份。
	if err := os.WriteFile(path, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	second, err := BackupCorruptConfig(path, now)
	if err != nil {
		t.Fatal(err)
	}
	if second == backup {
		t.Fatal("second backup reused the first backup path")
	}
	if got, _ := os.ReadFile(backup); string(got) != string(original) {
		t.Fatal("second backup overwrote the first")
	}
}

func TestBackupCorruptConfigMissingFile(t *testing.T) {
	if _, err := BackupCorruptConfig(filepath.Join(t.TempDir(), "missing.yaml"), time.Now()); err == nil {
		t.Fatal("expected error for missing file")
	}
}
