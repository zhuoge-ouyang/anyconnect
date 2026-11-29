//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestShortcutTargetsUseChineseDisplayName(t *testing.T) {
	targets := shortcutTargets(`C:\Users\Public\Desktop`, `C:\ProgramData`)
	want := []string{
		filepath.Join(`C:\Users\Public`, "Desktop", shortcutName),
		filepath.Join(`C:\ProgramData`, "Microsoft", "Windows", "Start Menu", "Programs", shortcutName),
	}

	if len(targets) != len(want) {
		t.Fatalf("shortcut target count = %d, want %d", len(targets), len(want))
	}
	for i := range want {
		if targets[i] != want[i] {
			t.Fatalf("target[%d] = %q, want %q", i, targets[i], want[i])
		}
		if filepath.Base(targets[i]) == legacyShortcutName {
			t.Fatalf("target[%d] still uses legacy shortcut name %q", i, legacyShortcutName)
		}
	}
}

func TestInstallerShortcutIconUsesCacheBustingFileName(t *testing.T) {
	got := filepath.Base(shortcutIconPath(`C:\InstallDir`))
	if got != shortcutIconFileName {
		t.Fatalf("shortcut icon basename = %q, want %q", got, shortcutIconFileName)
	}
}

func TestHasBundledTunToolsRequiresOpenConnectAndSingBox(t *testing.T) {
	dir := t.TempDir()
	if hasBundledTunTools(dir) {
		t.Fatal("hasBundledTunTools() returned true without bundled tools")
	}

	openConnect := filepath.Join(dir, "openconnect", "openconnect.exe")
	if err := os.MkdirAll(filepath.Dir(openConnect), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(openConnect, []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}
	if hasBundledTunTools(dir) {
		t.Fatal("hasBundledTunTools() returned true without sing-box.exe")
	}

	singBox := filepath.Join(dir, "tools", "sing-box.exe")
	if err := os.MkdirAll(filepath.Dir(singBox), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(singBox, []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}
	if !hasBundledTunTools(dir) {
		t.Fatal("hasBundledTunTools() returned false with both bundled tools")
	}
}

func TestNativeWizardPreservesInstallSequence(t *testing.T) {
	data, err := os.ReadFile("../../native/ui-host/Installer.cs")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	for _, want := range []string{"--has-bundled-tun-tools", "if(bundled!=0)", "--has-cisco", "--extract-cisco", "--write-install-state", "StartInstalledProgram(new ProcessStartInfo(Path.Combine(dir,", "anyconnect-split.exe"} {
		if !strings.Contains(source, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if strings.Index(source, "--prepare-overwrite") > strings.Index(source, "--install-payload") {
		t.Fatal("wrong installation ordering")
	}
	if strings.Contains(source, "powershell") {
		t.Fatal("wizard still launches PowerShell")
	}
}

func TestNativeRuntimePresentOnValidationMachine(t *testing.T) {
	if err := requireNativeUIRuntime(); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareOverwriteStopsAppTreeAndOrphanedDashboard(t *testing.T) {
	script := prepareOverwriteScript(`C:\InstallDir\anyconnect-split.exe`)

	for _, want := range []string{
		"taskkill.exe",
		"'/PID'",
		"'/T'",
		"'/F'",
		"$dashboardStatePath = Join-Path $installDir 'data\\dashboard-state.json'",
		"AnyConnect 分流管理台",
		"Get-TargetDashboardProcesses",
		"$stillDashboards.Count -gt 0",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("prepare overwrite script missing %q", want)
		}
	}
}

// buildQuitApp 把 testdata/quitapp 编译成 <dir>\anyconnect-split.exe。
func buildQuitApp(t *testing.T, dir string) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not on PATH")
	}
	out := filepath.Join(dir, appExeName)
	cmd := exec.Command(goBin, "build", "-o", out, "./testdata/quitapp")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build quitapp: %v\n%s", err, output)
	}
	return out
}

func TestPrepareOverwriteAsksRunningAppToQuitGracefully(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "安装 目录")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	app := exec.Command(buildQuitApp(t, dir))
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- app.Wait() }()
	t.Cleanup(func() { _ = app.Process.Kill() })

	script := exec.Command("powershell", "-NoProfile", "-Command", prepareOverwriteScript(filepath.Join(dir, appExeName)))
	output, err := script.CombinedOutput()
	if err != nil {
		t.Fatalf("prepare overwrite script: %v\n%s", err, output)
	}
	if err := <-exited; err != nil {
		t.Fatalf("old app did not exit cleanly (was it force-killed?): %v\nscript output:\n%s", err, output)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "graceful.txt")); err != nil || string(data) != "quit" {
		t.Fatalf("old app did not receive the quit command: %q %v", data, err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "data", "dashboard-commands", "*"))
	if len(left) != 0 {
		t.Fatalf("command files left behind: %v", left)
	}
}

func TestPrepareOverwriteForceStopsAndRemovesUnreadQuit(t *testing.T) {
	previous := overwriteGraceSeconds
	overwriteGraceSeconds = 2
	t.Cleanup(func() { overwriteGraceSeconds = previous })

	dir := t.TempDir()
	app := exec.Command(buildQuitApp(t, dir), "ignore")
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- app.Wait() }()
	t.Cleanup(func() { _ = app.Process.Kill() })

	if err := prepareOverwriteInstall(dir); err != nil {
		t.Fatalf("prepareOverwriteInstall: %v", err)
	}
	<-exited
	if _, err := os.Stat(filepath.Join(dir, "graceful.txt")); err == nil {
		t.Fatal("ignore-mode app unexpectedly handled quit")
	}
	// 未被读走的 quit 必须删除，否则新版本一启动就会退出。
	left, _ := filepath.Glob(filepath.Join(dir, "data", "dashboard-commands", "*"))
	if len(left) != 0 {
		t.Fatalf("unread quit command left for the new version: %v", left)
	}
}

func TestCleanupDuplicateDesktopShortcuts(t *testing.T) {
	for _, tc := range []struct {
		name         string
		publicTarget string
		personalKind string
		sameDesktop  bool
		wantRemoved  bool
		wantError    bool
	}{
		{name: "owned current and legacy", publicTarget: "owned", personalKind: "owned", wantRemoved: true},
		{name: "foreign target and custom arguments", publicTarget: "owned", personalKind: "custom"},
		{name: "missing public shortcut", personalKind: "owned"},
		{name: "foreign public shortcut", publicTarget: "foreign", personalKind: "owned"},
		{name: "same desktop", publicTarget: "owned", personalKind: "owned", sameDesktop: true},
		{name: "corrupt personal shortcut", publicTarget: "owned", personalKind: "corrupt", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			appPath := filepath.Join(root, "中文 安装目录", appExeName)
			personalDesktop := filepath.Join(root, "个人 桌面")
			publicDesktop := filepath.Join(root, "公共 桌面")
			if tc.sameDesktop {
				personalDesktop = publicDesktop
			}
			for _, dir := range []string{personalDesktop, publicDesktop, filepath.Dir(appPath)} {
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
			}
			makeShortcut := func(path, target, arguments string) {
				t.Helper()
				if err := createShortcut(path, target, filepath.Dir(target), shortcutIconPath(filepath.Dir(target))); err != nil {
					t.Fatal(err)
				}
				if arguments != "" {
					script := fmt.Sprintf("$ErrorActionPreference = 'Stop'; $ws = New-Object -ComObject WScript.Shell; $sc = $ws.CreateShortcut(%s); $sc.Arguments = %s; $sc.Save()", psQuote(path), psQuote(arguments))
					if output, err := exec.Command("powershell", "-NoProfile", "-Command", script).CombinedOutput(); err != nil {
						t.Fatalf("set shortcut arguments: %v: %s", err, output)
					}
				}
			}
			if tc.publicTarget != "" {
				target := appPath
				if tc.publicTarget == "foreign" {
					target = filepath.Join(root, "other", appExeName)
				}
				makeShortcut(filepath.Join(publicDesktop, shortcutName), target, "")
			}
			originals := make(map[string][]byte)
			for i, name := range []string{shortcutName, legacyShortcutName} {
				path := filepath.Join(personalDesktop, name)
				if tc.personalKind == "corrupt" {
					if err := os.WriteFile(path, []byte("invalid shell link"), 0644); err != nil {
						t.Fatal(err)
					}
				} else {
					target, arguments := appPath, ""
					if tc.personalKind == "custom" {
						if i == 0 {
							target = filepath.Join(root, "other", appExeName)
						} else {
							arguments = "--custom-profile"
						}
					}
					makeShortcut(path, target, arguments)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				originals[path] = data
			}
			publicPath := filepath.Join(publicDesktop, shortcutName)
			publicBefore, publicErr := os.ReadFile(publicPath)
			for attempt := 0; attempt < 2; attempt++ {
				err := cleanupDuplicateDesktopShortcuts(appPath, personalDesktop, publicDesktop)
				if (err != nil) != tc.wantError {
					t.Fatalf("cleanup attempt %d: error = %v, wantError = %v", attempt, err, tc.wantError)
				}
				for path, before := range originals {
					after, err := os.ReadFile(path)
					if tc.wantRemoved {
						if !os.IsNotExist(err) {
							t.Fatalf("duplicate still exists: %s, error = %v", path, err)
						}
					} else if err != nil || string(after) != string(before) {
						t.Fatalf("personal shortcut changed: %s, error = %v", path, err)
					}
				}
				if publicErr == nil {
					after, err := os.ReadFile(publicPath)
					if err != nil || string(after) != string(publicBefore) {
						t.Fatalf("public shortcut changed: %v", err)
					}
				}
			}
		})
	}
}
