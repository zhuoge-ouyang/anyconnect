//go:build windows

package installation

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestShortcutMatches(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "中文 程序", "anyconnect-split.exe")
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("isolated shortcut target; never executed"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, savedTarget, expectedTarget, arguments string
		want                                         bool
	}{
		{"same target", target, target, "", true},
		{"case insensitive", target, strings.ToUpper(target), "", true},
		{"clean path", target, filepath.Dir(target) + `\unused\..\anyconnect-split.exe`, "", true},
		{"different target", filepath.Join(root, "other.exe"), target, "", false},
		{"arguments", target, target, "--dashboard", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			link := filepath.Join(root, tc.name+" 分流守卫.lnk")
			writeTestShortcut(t, link, tc.savedTarget, tc.arguments)
			got, err := ShortcutMatches(link, tc.expectedTarget)
			if err != nil || got != tc.want {
				t.Fatalf("ShortcutMatches() = %v, %v; want %v, nil", got, err, tc.want)
			}
		})
	}
	t.Run("missing", func(t *testing.T) {
		if got, err := ShortcutMatches(filepath.Join(root, "missing.lnk"), target); got || err != nil {
			t.Fatalf("missing shortcut = %v, %v; want false, nil", got, err)
		}
	})
	t.Run("corrupt", func(t *testing.T) {
		link := filepath.Join(root, "corrupt.lnk")
		if err := os.WriteFile(link, []byte("not a Shell Link"), 0644); err != nil {
			t.Fatal(err)
		}
		if got, err := ShortcutMatches(link, target); got || err == nil {
			t.Fatalf("corrupt shortcut = %v, %v; want false and an error", got, err)
		}
	})
	t.Run("already initialized COM", func(t *testing.T) {
		link := filepath.Join(root, "initialized.lnk")
		writeTestShortcut(t, link, target, "")
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		ole32 := windows.NewLazySystemDLL("ole32.dll")
		hr, _, _ := ole32.NewProc("CoInitializeEx").Call(0, 2)
		if hr != 0 && hr != 1 {
			t.Fatalf("CoInitializeEx failed: 0x%08x", uint32(hr))
		}
		defer ole32.NewProc("CoUninitialize").Call()
		for range 2 {
			if got, err := ShortcutMatches(link, target); !got || err != nil {
				t.Fatalf("initialized COM = %v, %v; want true, nil", got, err)
			}
		}
	})
}

func writeTestShortcut(t *testing.T, link, target, arguments string) {
	t.Helper()
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	script := fmt.Sprintf("$ErrorActionPreference='Stop'; $shell=New-Object -ComObject WScript.Shell; $link=$shell.CreateShortcut(%s); $link.TargetPath=%s; $link.Arguments=%s; $link.Save()", quote(link), quote(target), quote(arguments))
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create isolated shortcut: %v\n%s", err, output)
	}
}
