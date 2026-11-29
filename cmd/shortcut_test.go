package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/user/anyconnect-split/internal/installation"
)

func TestEnsureDesktopShortcutUsesExistingPublicEntry(t *testing.T) {
	for _, name := range []string{desktopShortcutName, legacyDesktopShortcutName} {
		t.Run(name, func(t *testing.T) {
			personal, public := testDesktopFolders(t)
			target := testShortcutExecutable(t)
			publicShortcut := filepath.Join(public, name)
			if err := createShortcutCOM(publicShortcut, target, filepath.Dir(target), "", shortcutDescription); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(publicShortcut)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				ensureDesktopShortcutAt(context.Background(), personal, public)
			}
			entries, err := os.ReadDir(personal)
			if err != nil || len(entries) != 0 {
				t.Fatalf("personal desktop changed: %v, %v", entries, err)
			}
			after, err := os.ReadFile(publicShortcut)
			if err != nil || string(after) != string(before) {
				t.Fatalf("public shortcut changed: %v", err)
			}
		})
	}
}

func TestEnsureDesktopShortcutCreatesOnlyOnePersonalEntry(t *testing.T) {
	personal, public := testDesktopFolders(t)
	for range 2 {
		ensureDesktopShortcutAt(context.Background(), personal, public)
	}
	entries, err := os.ReadDir(personal)
	if err != nil || len(entries) != 1 || entries[0].Name() != desktopShortcutName {
		t.Fatalf("personal desktop = %v, %v; want one default entry", entries, err)
	}
	matches, err := installation.ShortcutMatches(filepath.Join(personal, desktopShortcutName), testShortcutExecutable(t))
	if err != nil || !matches {
		t.Fatalf("created shortcut does not launch this executable: %v", err)
	}
}

func TestEnsureDesktopShortcutPreservesPersonalEntry(t *testing.T) {
	for _, name := range []string{desktopShortcutName, legacyDesktopShortcutName} {
		t.Run(name, func(t *testing.T) {
			personal, public := testDesktopFolders(t)
			target := testShortcutExecutable(t)
			if err := createShortcutCOM(filepath.Join(personal, name), target, filepath.Dir(target), "", shortcutDescription); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				ensureDesktopShortcutAt(context.Background(), personal, public)
			}
			entries, err := os.ReadDir(personal)
			if err != nil || len(entries) != 1 || entries[0].Name() != desktopShortcutName {
				t.Fatalf("personal desktop = %v, %v; want one renamed or existing entry", entries, err)
			}
		})
	}
}

func TestEnsureDesktopShortcutDoesNotRewriteAnotherInstallation(t *testing.T) {
	personal, public := testDesktopFolders(t)
	publicShortcut := filepath.Join(public, desktopShortcutName)
	otherTarget := filepath.Join(t.TempDir(), "other.exe")
	if err := createShortcutCOM(publicShortcut, otherTarget, filepath.Dir(otherTarget), "", shortcutDescription); err != nil {
		t.Fatal(err)
	}
	ensureDesktopShortcutAt(context.Background(), personal, public)
	matches, err := installation.ShortcutMatches(publicShortcut, otherTarget)
	if err != nil || !matches {
		t.Fatalf("other installation's entry changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(personal, desktopShortcutName)); err != nil {
		t.Fatalf("missing personal entry for this executable: %v", err)
	}
}

func TestEnsureDesktopShortcutReportsUnreadablePublicEntryWithoutCreatingDuplicate(t *testing.T) {
	personal, public := testDesktopFolders(t)
	if err := os.WriteFile(filepath.Join(public, desktopShortcutName), []byte("invalid shortcut"), 0600); err != nil {
		t.Fatal(err)
	}
	ensureDesktopShortcutAt(context.Background(), personal, public)
	entries, err := os.ReadDir(personal)
	if err != nil || len(entries) != 0 {
		t.Fatalf("unexpected personal entry after inspection failure: %v, %v", entries, err)
	}
}

func testDesktopFolders(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	personal := filepath.Join(root, "个人 桌面")
	public := filepath.Join(root, "公共 桌面")
	for _, dir := range []string{personal, public} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return personal, public
}

func testShortcutExecutable(t *testing.T) string {
	t.Helper()
	target, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	target, err = filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	return target
}
