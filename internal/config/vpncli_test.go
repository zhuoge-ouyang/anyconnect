package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveVPNCLIPathPreservesConfiguredFile(t *testing.T) {
	dir := t.TempDir()
	withTrustedRoots(t, dir)
	custom := filepath.Join(dir, "custom-vpncli.exe")
	if err := os.WriteFile(custom, []byte("isolated test executable"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveVPNCLIPath(custom)
	if err != nil || got != custom {
		t.Fatalf("ResolveVPNCLIPath() = %q, %v; want configured %q", got, err, custom)
	}
}

func TestResolveVPNCLIPathRedetectsRemovedClient(t *testing.T) {
	dir := t.TempDir()
	withTrustedRoots(t, dir)
	old := filepath.Join(dir, "removed-client", "vpncli.exe")
	directory := filepath.Join(dir, "directory-vpncli.exe")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(dir, "installed-vpncli.exe")
	if err := os.WriteFile(installed, []byte("isolated test executable"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := resolveVPNCLIPath(old, []string{old, directory, installed})
	if err != nil || got != installed {
		t.Fatalf("resolveVPNCLIPath() = %q, %v; want installed %q", got, err, installed)
	}
}

func TestResolveVPNCLIPathReportsMissingClient(t *testing.T) {
	removed := filepath.Join(t.TempDir(), "removed-vpncli.exe")
	for _, configured := range []string{"", removed, t.TempDir()} {
		got, err := resolveVPNCLIPath(configured, []string{removed})
		if got != "" || err == nil {
			t.Fatalf("resolveVPNCLIPath(%q) = %q, %v; want no path and error", configured, got, err)
		}
		if configured != "" && !strings.Contains(err.Error(), configured) {
			t.Fatalf("missing configured path in error: %v", err)
		}
	}
}

func TestVPNCLIPathCandidatesPreferSecureClient(t *testing.T) {
	paths := vpnCLIPathCandidates()
	if len(paths) != 4 || !strings.Contains(paths[0], `Cisco Secure Client\vpncli.exe`) || !strings.Contains(paths[2], `Cisco AnyConnect Secure Mobility Client\vpncli.exe`) {
		t.Fatalf("unexpected Cisco detection order: %v", paths)
	}
}
